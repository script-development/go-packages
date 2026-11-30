package ui

import (
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
)

func say(w io.Writer) {
	fmt.Println("a")                  // want `fmt.Println outside package main`
	fmt.Printf("%s", "b")             // want `fmt.Printf outside package main`
	println("c")                      // want `println outside package main`
	print("d")                        // want `print outside package main`
	log.Printf("%s", "e")             // want `log.Printf outside package main`
	log.Fatal("f")                    // want `log.Fatal outside package main`
	log.Panicln("g")                  // want `log.Panicln outside package main`
	fmt.Fprintln(os.Stderr, "h")      // want `fmt.Fprintln to os.Stderr outside package main`
	fmt.Fprintf(os.Stdout, "%s", "i") // want `fmt.Fprintf to os.Stdout outside package main`
	fmt.Fprintln(w, "to the writer it was given")
	_ = fmt.Sprintf("%s", "a string")
	slog.Info("through the logger")
	say := fmt.Println // want `fmt.Println outside package main`
	say("j")
}
