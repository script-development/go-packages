package pgwire

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"
)

type exchange struct {
	ctx      context.Context
	stop     func() bool
	done     chan struct{}
	canceled bool
}

func (c *Conn) begin(ctx context.Context) error {
	switch c.state {
	case StateBusy:
		return ErrBusy
	case StateBroken:
		return ErrBroken
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	c.state = StateBusy
	done := make(chan struct{})
	c.ex = exchange{ctx: ctx, done: done}
	c.ex.stop = context.AfterFunc(ctx, func() {
		defer close(done)
		c.sendCancel()
	})

	return nil
}

// finish ends the exchange. A Conn whose cancel was sent goes back to Idle only when the server
// answered it with 57014 in this exchange: a cancel that arrives after ReadyForQuery would stop the
// next statement instead, so a Conn that finished on its own while a cancel was on its way is discarded.
func (c *Conn) finish(err error, broken bool) error {
	ex := c.ex
	c.ex = exchange{}

	if ex.stop != nil && !ex.stop() {
		if !ex.canceled {
			broken = true
		}
		if !broken {
			<-ex.done
			if c.netConn.SetDeadline(time.Time{}) != nil {
				broken = true
			}
		}
		if err != nil {
			err = fmt.Errorf("%w: %w", ex.ctx.Err(), err)
		}
	}

	if broken {
		c.state = StateBroken
		_ = c.netConn.Close()
	} else {
		c.state = StateIdle
	}

	return err
}

// sendCancel bounds the rest of the exchange by the grace period, then asks the server, on a
// connection of its own in the same sslmode, to cancel what this Conn's backend is running.
func (c *Conn) sendCancel() {
	_ = c.netConn.SetDeadline(time.Now().Add(c.cancelGrace))

	ctx, cancel := context.WithTimeout(context.Background(), c.cancelGrace)
	defer cancel()
	nc, err := open(ctx, c.cfg)
	if err != nil {
		return
	}
	defer nc.Close()
	_ = nc.SetDeadline(time.Now().Add(c.cancelGrace))

	var b [16]byte
	binary.BigEndian.PutUint32(b[0:], 16)
	binary.BigEndian.PutUint32(b[4:], cancelRequestCode)
	binary.BigEndian.PutUint32(b[8:], c.pid)
	binary.BigEndian.PutUint32(b[12:], c.key)
	_, _ = nc.Write(b[:])
}
