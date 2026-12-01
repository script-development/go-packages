package yields

import "fmt"

type Crop struct {
	Weight int
	Grade  string
}

type Report struct {
	Crop  Crop
	Err   error        // want `Report.Err holds error: give it a concrete type`
	Label fmt.Stringer // want `Report.Label holds fmt.Stringer: give it a concrete type`
}
