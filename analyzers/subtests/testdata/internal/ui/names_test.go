package ui

import "testing"

type row struct{ name string }

type runner struct{}

func (runner) Run(string, int) {}

type suite struct{ t *testing.T }

const known = "a constant name"

const shouldKnown = "should read a constant"

func TestNames(t *testing.T) {
	t.Run("should say what it holds", func(t *testing.T) {
		t.Run("an inner name", func(t *testing.T) {}) // want `subtest "an inner name" doesn.t start with "should "`
	})
	t.Run("a bare name", func(t *testing.T) {}) // want `subtest "a bare name" doesn.t start with "should "`
	t.Run("should lead with a literal "+t.Name(), func(t *testing.T) {})
	t.Run(t.Name()+" should come first", func(t *testing.T) {}) // want `a subtest name the rule can.t read`

	cases := []struct {
		name string
		n    int
	}{{"should take a positional name", 1}, {name: "a keyed name", n: 2}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {}) // want `subtest "a keyed name" doesn.t start with "should "`
	}
	for _, c := range []struct{ name string }{{"should range over its own table"}, {"an inline name"}} {
		t.Run(c.name, func(t *testing.T) {}) // want `subtest "an inline name" doesn.t start with "should "`
	}
	for _, c := range []row{{"a named row type"}} {
		t.Run(c.name, func(t *testing.T) {}) // want `a subtest name the rule can.t read`
	}

	name := "should not be guessed"
	t.Run(name, func(t *testing.T) {})  // want `a subtest name the rule can.t read`
	t.Run("a named function", helper)   // want `subtest "a named function" doesn.t start with "should "`
	t.Run(known, func(t *testing.T) {}) // want `subtest "a constant name" doesn.t start with "should "`
	t.Run(shouldKnown, func(t *testing.T) {})

	runner{}.Run("not a test", 1)
	var r runner
	r.Run("not a test either", 2)

	copied := t
	copied.Run("a run on a copy", func(t *testing.T) {}) // want `subtest "a run on a copy" doesn.t start with "should "`
	s := suite{t: t}
	s.t.Run("a run through a field", func(t *testing.T) {}) // want `subtest "a run through a field" doesn.t start with "should "`
}

func helper(t *testing.T) {}

func TestMain(m *testing.M) { m.Run() }
