package pgwire

type rowsStage int

const (
	rowsOpen rowsStage = iota
	resultDone
	rowsFinished
)

// Rows streams an exchange's results. The Conn stays busy until Close, or until Next and
// NextResult have read to the end, and the query's context holds until then.
type Rows struct {
	c      *Conn
	fields []Field
	values [][]byte
	tag    string
	err    error
	stage  rowsStage
}

func (c *Conn) openRows() (*Rows, error) {
	r := &Rows{c: c}
	if err := c.flush(); err != nil {
		r.end(err, true)

		return nil, r.err
	}
	if !r.advance() && r.err != nil {
		return nil, r.err
	}

	return r, nil
}

func (r *Rows) Fields() []Field {
	return r.fields
}

// Values is the current row, a nil value being NULL. It is valid until the next call on r.
func (r *Rows) Values() [][]byte {
	return r.values
}

// CommandTag is the current result's tag, such as "INSERT 0 1", once its rows are read. After
// Close it is the last result's.
func (r *Rows) CommandTag() string {
	return r.tag
}

func (r *Rows) Err() error {
	return r.err
}

func (r *Rows) Next() bool {
	r.values = r.values[:0]
	for r.stage == rowsOpen {
		typ, body, err := r.c.receive()
		if err != nil {
			r.end(err, true)

			return false
		}
		switch typ {
		case 'D':
			if err := r.row(body); err != nil {
				r.end(err, true)

				return false
			}

			return true
		case 'C':
			if !r.complete(body) {
				return false
			}
			r.stage = resultDone
		case 'E':
			r.fail(body)
		case 'N', 'S', 'A':
			r.backgroundOrEnd(typ, body)
		default:
			r.end(unexpected(typ), true)
		}
	}

	return false
}

func (r *Rows) NextResult() bool {
	for r.Next() {
	}
	if r.stage != resultDone {
		return false
	}

	return r.advance()
}

func (r *Rows) Close() error {
	for r.NextResult() {
	}

	return r.err
}

func (r *Rows) advance() bool {
	r.values = nil
	for r.stage != rowsFinished {
		typ, body, err := r.c.receive()
		if err != nil {
			r.end(err, true)

			return false
		}
		switch typ {
		case '1', '2', 'n':
		case 'T':
			fields, err := parseRowDescription(body)
			if err != nil {
				r.end(err, true)

				return false
			}
			r.fields, r.tag, r.stage = fields, "", rowsOpen

			return true
		case 'C':
			r.fields = nil
			if !r.complete(body) {
				return false
			}
			r.stage = resultDone

			return true
		case 'I':
			r.fields, r.tag, r.stage = nil, "", resultDone

			return true
		case 'Z':
			r.ready(body)
		case 'E':
			r.fail(body)
		case 'N', 'S', 'A':
			r.backgroundOrEnd(typ, body)
		default:
			r.end(unexpected(typ), true)
		}
	}

	return false
}

func (r *Rows) row(body []byte) error {
	m := msgReader{b: body}
	n := int(m.uint16())
	if m.bad || n != len(r.fields) || 4*n > len(m.b) {
		return malformed("DataRow")
	}
	if cap(r.values) < n {
		r.values = make([][]byte, n)
	}
	r.values = r.values[:n]
	for i := range r.values {
		size := int32(m.uint32())
		if size == -1 {
			r.values[i] = nil

			continue
		}
		r.values[i] = m.next(int(size))
	}
	if m.bad || len(m.b) != 0 {
		return malformed("DataRow")
	}

	return nil
}

func (r *Rows) complete(body []byte) bool {
	m := msgReader{b: body}
	r.tag = m.cstring()
	if m.bad || len(m.b) != 0 {
		r.end(malformed("CommandComplete"), true)

		return false
	}

	return true
}

// fail takes an ErrorResponse. The server sends nothing more of the exchange but its
// ReadyForQuery, which drain reads.
func (r *Rows) fail(body []byte) {
	e, err := r.c.serverError(body)
	if err != nil {
		r.end(err, true)

		return
	}
	if e.fatal() {
		r.end(e, true)

		return
	}
	r.err = e
	r.drain()
}

func (r *Rows) drain() {
	for r.stage != rowsFinished {
		typ, body, err := r.c.receive()
		if err != nil {
			r.end(err, true)

			return
		}
		switch typ {
		case 'Z':
			r.ready(body)
		case 'N', 'S', 'A':
			r.backgroundOrEnd(typ, body)
		}
	}
}

func (r *Rows) ready(body []byte) {
	if err := r.c.ready(body); err != nil {
		r.end(err, true)

		return
	}
	r.end(r.err, false)
}

func (r *Rows) backgroundOrEnd(typ byte, body []byte) {
	if err := r.c.background(typ, body); err != nil {
		r.end(err, true)
	}
}

func (r *Rows) end(err error, broken bool) {
	r.err = r.c.finish(err, broken)
	r.values = nil
	r.stage = rowsFinished
}
