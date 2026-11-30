package pgwire

const UniqueViolation = "23505"

const queryCanceled = "57014"

const invalidPassword = "28P01"

type Error struct {
	Severity   string
	Code       string
	Message    string
	Detail     string
	Hint       string
	Position   string
	Where      string
	Schema     string
	Table      string
	Column     string
	DataType   string
	Constraint string
}

// Error leaves out Detail, which can quote the row's values.
func (e *Error) Error() string {
	return "pgwire: " + e.Severity + " " + e.Code + ": " + e.Message
}

func (e *Error) fatal() bool {
	return e.Severity == "FATAL" || e.Severity == "PANIC"
}

func parseError(body []byte) (*Error, error) {
	m := msgReader{b: body}
	e := &Error{}
	for {
		field := m.byte()
		if m.bad || field == 0 {
			break
		}
		v := m.cstring()
		switch field {
		// 'S' is localised and 'V' is not; a server sends both, 'V' after 'S'.
		case 'S':
			if e.Severity == "" {
				e.Severity = v
			}
		case 'V':
			e.Severity = v
		case 'C':
			e.Code = v
		case 'M':
			e.Message = v
		case 'D':
			e.Detail = v
		case 'H':
			e.Hint = v
		case 'P':
			e.Position = v
		case 'W':
			e.Where = v
		case 's':
			e.Schema = v
		case 't':
			e.Table = v
		case 'c':
			e.Column = v
		case 'd':
			e.DataType = v
		case 'n':
			e.Constraint = v
		}
	}
	if m.bad || len(m.b) != 0 {
		return nil, malformed("ErrorResponse")
	}

	return e, nil
}

func (c *Conn) serverError(body []byte) (*Error, error) {
	e, err := parseError(body)
	if err == nil && e.Code == queryCanceled {
		c.ex.canceled = true
	}

	return e, err
}
