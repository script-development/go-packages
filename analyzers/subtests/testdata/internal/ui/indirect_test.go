package ui

import "testing"

func pair() (string, func(*testing.T)) { return "should come from a call", nil }

func TestIndirect(t *testing.T) {
	(*testing.T).Run(t, "a method expression", func(t *testing.T) {}) // want `subtest "a method expression" doesn.t start with "should "`
	(*testing.T).Run(t, "should read a method expression", func(t *testing.T) {})
	run := t.Run // want `a subtest name the rule can.t read: call \(\*testing.T\).Run, don.t hold it as a value`
	run("a bound method", func(t *testing.T) {})
	call := (*testing.T).Run // want `a subtest name the rule can.t read: call \(\*testing.T\).Run`
	call(t, "a held method expression", func(t *testing.T) {})
	t.Run(pair()) // want `a subtest name the rule can.t read: use a literal`
	_ = runner{}.Run
}
