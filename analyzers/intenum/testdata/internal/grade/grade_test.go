package grade

type Label string

const (
	Sweet Label = "sweet"
	Sour  Label = "sour"
)

const (
	One Crate = iota
	Two
)
