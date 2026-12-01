package stone

type Row int

const (
	East Row = iota // want `enum constant East is computed from iota`
	West            // want `enum constant West takes its value from the one above`
)
