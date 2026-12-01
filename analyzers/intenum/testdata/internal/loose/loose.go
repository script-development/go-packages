package loose

type Size string

const (
	Small Size = "s"
	Large      = Size("l")
)

type Count int

const (
	None Count = iota
	Some
)
