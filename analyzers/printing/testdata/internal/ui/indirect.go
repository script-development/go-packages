package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
)

var emit = fmt.Fprintln // want `fmt.Fprintln as a value outside package main: call it, so its writer can be read`

func indirect(w io.Writer, b *strings.Builder) {
	emit(os.Stdout, "a")
	write := fmt.Fprintf // want `fmt.Fprintf as a value outside package main`
	write(os.Stderr, "%s", "b")
	fmt.Fprintln(io.Writer(os.Stderr), "c")           // want `fmt.Fprintln to os.Stderr outside package main`
	fmt.Fprint(io.Writer((*os.File)(os.Stdout)), "d") // want `fmt.Fprint to os.Stdout outside package main`
	fmt.Fprintln(io.Writer(w), "to the writer it was given")
	fmt.Fprintln(io.Writer(b), "to a builder")
	_ = fmt.Sprint
}
