package validation

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Catalog holds one locale's lines, as an app's lang/<locale>/validation.php and <locale>.json
// hold them. A line it lacks is Laravel's English one, as with fallback_locale en.
type Catalog struct {
	// Lines are validation.php's lines by their keys: a rule's name, and for min, max and between
	// one line per type, "min.numeric", "min.array" and "min.string".
	Lines map[string]string
	// Attributes are validation.attributes as Arr::dot flattens them: the name an attribute shows
	// in place of its key. A key equal to the attribute wins, then the first key, in order, whose
	// each "*" matches one segment.
	Attributes []Line
	// Custom are validation.custom as Arr::dot flattens them: "<attribute>.<rule>", and for min,
	// max and between "<attribute>.<rule>.<type>", which is looked up first. A key equal to the one
	// looked up wins, then the first key, in order, whose each "*" matches any text, dots included.
	Custom []Line
	// MoreError and MoreErrors are the JSON lines "(and :count more error)" and "(and :count more
	// errors)", which follow the first message in the summary.
	MoreError, MoreErrors string
}

type Line struct{ Key, Text string }

type pattern struct {
	re   *regexp.Regexp
	text string
}

type catalog struct {
	lines          map[string]string
	attributes     map[string]string
	attributeGlobs []pattern
	custom         map[string]string
	customGlobs    []pattern
	more, moreMany string
	messages       []message
}

type message struct {
	key  string
	re   *regexp.Regexp
	text string
}

// compileCatalog refuses what Laravel takes but can't answer well with; the README says why for
// each.
func compileCatalog(c Catalog) (*catalog, error) {
	out := &catalog{
		lines: map[string]string{}, attributes: map[string]string{}, custom: map[string]string{},
		more: "(and :count more error)", moreMany: "(and :count more errors)",
	}
	for k, t := range c.Lines {
		if err := check("Lines", k, t); err != nil {
			return nil, err
		}
		out.lines[k] = t
	}
	for _, l := range c.Attributes {
		if err := check("Attributes", l.Key, l.Text); err != nil {
			return nil, err
		}
		if _, ok := out.attributes[l.Key]; ok {
			return nil, fmt.Errorf("validation: Attributes holds %q twice", l.Key)
		}
		out.attributes[l.Key] = l.Text
		if strings.Contains(l.Key, "*") {
			out.attributeGlobs = append(out.attributeGlobs, pattern{glob(l.Key, "[^.]*"), l.Text})
		}
	}
	for _, l := range c.Custom {
		if err := check("Custom", l.Key, l.Text); err != nil {
			return nil, err
		}
		if _, ok := out.custom[l.Key]; ok {
			return nil, fmt.Errorf("validation: Custom holds %q twice", l.Key)
		}
		for _, p := range out.customGlobs {
			if p.re.MatchString(l.Key) {
				return nil, fmt.Errorf("validation: Custom's %q comes after a pattern that matches it", l.Key)
			}
		}
		out.custom[l.Key] = l.Text
		if strings.Contains(l.Key, "*") {
			out.customGlobs = append(out.customGlobs, pattern{glob(l.Key, ".*"), l.Text})
		}
	}
	for _, m := range []struct {
		field, text string
		to          *string
	}{{"MoreError", c.MoreError, &out.more}, {"MoreErrors", c.MoreErrors, &out.moreMany}} {
		if m.text == "" {
			continue
		}
		if err := check(m.field, "", m.text); err != nil {
			return nil, err
		}
		if t := strings.TrimLeft(m.text, " \t\n\v\f\r"); strings.Contains(m.text, "|") || strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			return nil, errors.New("validation: " + m.field + " holds the plural syntax of Laravel's choice")
		}
		*m.to = m.text
	}

	return out, nil
}

// compileMessages takes "" and "0", which Laravel prints as they are, and a key after a pattern
// that matches it, which Laravel's order settles.
func compileMessages(ls []Line) ([]message, error) {
	out := make([]message, 0, len(ls))
	seen := map[string]bool{}
	for _, l := range ls {
		if !utf8.ValidString(l.Key) || !utf8.ValidString(l.Text) {
			return nil, errors.New("validation: Messages holds text that isn't UTF-8")
		}
		if seen[l.Key] {
			return nil, fmt.Errorf("validation: Messages holds %q twice", l.Key)
		}
		seen[l.Key] = true
		m := message{key: l.Key, text: l.Text}
		if strings.Contains(l.Key, "*") {
			m.re = glob(l.Key, "[^.]*")
		}
		out = append(out, m)
	}

	return out, nil
}

func check(field, key, text string) error {
	switch {
	case text == "" || text == "0":
		return fmt.Errorf("validation: %s %q is empty or \"0\", which Laravel reads as no line", field, key)
	case !utf8.ValidString(key) || !utf8.ValidString(text):
		return errors.New("validation: " + field + " holds text that isn't UTF-8")
	}

	return nil
}

// glob is a key whose each "*" matches what star matches: Str::is's ".*" for custom lines, and
// "[^.]*" for attribute names.
func glob(key, star string) *regexp.Regexp {
	parts := strings.Split(key, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}

	return regexp.MustCompile(`(?s)^` + strings.Join(parts, star) + `\z`)
}

// customLine is getCustomMessageFromTranslator for one key.
func (c *catalog) customLine(key string) (string, bool) {
	return matchLine(c.custom, c.customGlobs, key)
}

// message is getFromLocalArray over a FormRequest's messages().
func (c *catalog) message(name, rule string) (string, bool) {
	return c.messageAt(name+"."+rule, rule, name)
}

func (c *catalog) messageAt(keys ...string) (string, bool) {
	for _, k := range keys {
		for _, m := range c.messages {
			if m.re == nil && m.key == k || m.re != nil && m.re.MatchString(k) {
				return m.text, true
			}
		}
	}

	return "", false
}

// attribute is getAttributeFromTranslations.
func (c *catalog) attribute(name string) (string, bool) {
	return matchLine(c.attributes, c.attributeGlobs, name)
}

// matchLine takes a key's own line first, then the first pattern that matches it.
func matchLine(lines map[string]string, globs []pattern, key string) (string, bool) {
	if t, ok := lines[key]; ok {
		return t, true
	}
	for _, p := range globs {
		if p.re.MatchString(key) {
			return p.text, true
		}
	}

	return "", false
}

func (c *catalog) moreErrors(n int) string {
	line := c.moreMany
	if n == 1 {
		line = c.more
	}
	s := strconv.Itoa(n)

	return strings.NewReplacer(":count", s, ":Count", s, ":COUNT", s).Replace(line)
}
