package grade

type Crate int

const (
	Empty Crate = iota // want `enum constant Empty is computed from iota: write its value`
	Full               // want `enum constant Full takes its value from the one above: give it its own`
)

type Mark uint8

const Bruised Mark = 1 << iota // want `enum constant Bruised is computed from iota`

type Shade string // want `enum Shade is over string: an enum's type is an integer`

const (
	Pale Shade = "pale"
	Deep       = Shade("deep")
)

type Share float64 // want `enum Share is over float64`

const Quarter Share = 0.25

type Season int

const (
	Spring Season = 1
	Summer        // want `enum constant Summer takes its value from the one above`
)

func sort() {
	const opening Crate = iota // want `enum constant opening is computed from iota`
	_ = opening
}
