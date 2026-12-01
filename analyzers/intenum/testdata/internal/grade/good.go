package grade

import "time"

type Ripeness int

const (
	Green Ripeness = 0
	Ripe  Ripeness = 1
)

const Rotten = Ripeness(2)

type sessionKey int

const pickerKey sessionKey = 0

type Grams int64

func (g Grams) Kilos() int64 { return int64(g) / 1000 }

type Variety string

func (v Variety) String() string { return string(v) }

const (
	north = iota
	south
)

const ripen time.Duration = 3 * time.Hour

const (
	brisk time.Duration = iota
	gentle
)
