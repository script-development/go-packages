package answers

import "example.test/grove/internal/forms"

type Receipt struct {
	ID    int64
	Parts []forms.Part
}
