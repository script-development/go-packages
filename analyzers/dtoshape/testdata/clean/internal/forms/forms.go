package forms

import (
	"encoding/json"
	"time"

	"example.test/grove/internal/check"
)

type Upload struct {
	Name   string
	At     time.Time
	Tags   []string
	Limits map[string]int
	Parts  []Part
	Body   json.RawMessage
	Retry  *int
	Size   check.Field[int64]
	Shards check.Field[[]Part]
}

type Part struct {
	Size  int64
	Child *Part
}

type Forget struct{ ID int64 }

type Kind int
