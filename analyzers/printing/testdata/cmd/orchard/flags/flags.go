package flags

import "fmt"

func usage() { fmt.Println("a library under cmd/") } // want `fmt.Println outside package main`
