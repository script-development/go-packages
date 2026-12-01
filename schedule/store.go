package schedule

import (
	"context"
	"time"
)

// Store keeps each job's last succeeded slot, and hands out each job's exclusive ownership.
//
// Ownership must end when its holder's process or connection dies, and only then: a claim that
// outlives a dead holder blocks its job for good. A Postgres session advisory lock held on a
// dedicated connection meets this, as does a lease with an owner id, a bounded expiry the holder
// renews, and a fencing check on the success write.
type Store interface {
	// Acquire takes the job's ownership. ok is false when a live holder has it.
	Acquire(ctx context.Context, job string) (h Hold, ok bool, err error)
}

// Hold is one holder's ownership of a job. Reads and the success write go through it, so nothing read
// without ownership decides a run.
type Hold interface {
	// Token is this acquisition's fencing token: higher than any earlier acquisition of the job got.
	Token() int64
	// Lost is closed as soon as the store knows the ownership has ended other than by Release. A
	// holder learns of its loss later than the store, so a peer may already hold the job by then.
	Lost() <-chan struct{}
	LastSuccess(ctx context.Context) (slot time.Time, ok bool, err error)
	// RecordSuccess fails, writing nothing, once this holder has lost ownership.
	RecordSuccess(ctx context.Context, slot time.Time) error
	// Release ends the ownership even when it returns an error: a store that can't release cleanly
	// drops what holds it, such as the connection, so the job isn't held while the process lives.
	Release(ctx context.Context) error
}
