// Package tomlkv reads and writes vmchamp's own flat TOML files: a
// project's settings (package settings) and vmchamp's config (package
// config). Each has top-level keys only, of strings, whole numbers,
// booleans and lists of strings; # starts a comment. Errors name the
// line.
package tomlkv

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Kind is the type of a key's value in the file.
type Kind int

const (
	String Kind = iota
	Int
	Bool
	List // of strings
)

// Want names k for an error: "a whole number", ...
func (k Kind) Want() string {
	switch k {
	case Int:
		return "a whole number"
	case Bool:
		return "true or false"
	case List:
		return `a list of strings, as ["a", "b"]`
	}
	return `a string in quotes, as "x"`
}

// Decode reads the TOML file b into its keys; a file that does not read
// is an error with its line.
func Decode(b []byte) (map[string]any, error) {
	m := map[string]any{}
	if err := toml.Unmarshal(b, &m); err != nil {
		var de *toml.DecodeError
		if errors.As(err, &de) {
			row, _ := de.Position()
			msg := strings.TrimPrefix(de.Error(), "toml: ")
			if strings.Contains(msg, "at start of value") || strings.Contains(msg, "expected keyword") {
				msg += ` (a string goes in quotes: "x")`
			}
			return nil, fmt.Errorf("line %d: %s", row, msg)
		}
		return nil, err
	}
	return m, nil
}

// Text is v, a value of Decode's, as text of kind k: a number in
// decimal, a bool as true or false, a list's strings joined by commas.
// A value of another type is an error naming what k wants.
func Text(k Kind, v any) (string, error) {
	bad := fmt.Errorf("want %s, not %s", k.Want(), typeName(v))
	switch k {
	case String:
		if s, ok := v.(string); ok {
			return s, nil
		}
	case Int:
		if n, ok := v.(int64); ok {
			return strconv.FormatInt(n, 10), nil
		}
	case Bool:
		if b, ok := v.(bool); ok {
			return strconv.FormatBool(b), nil
		}
	case List:
		l, ok := v.([]any)
		if !ok {
			return "", bad
		}
		ss := make([]string, len(l))
		for i, e := range l {
			s, ok := e.(string)
			if !ok || strings.Contains(s, ",") {
				return "", fmt.Errorf("want %s, not a list with %s", k.Want(), typeName(e))
			}
			ss[i] = s
		}
		return strings.Join(ss, ","), nil
	}
	return "", bad
}

// typeName names the TOML type of v, a value of Decode's.
func typeName(v any) string {
	switch v := v.(type) {
	case string:
		if strings.Contains(v, ",") {
			return "a string with a comma"
		}
		return "a string"
	case int64:
		return "a number"
	case float64:
		return "a decimal number"
	case bool:
		return "a boolean"
	case []any:
		return "a list"
	case map[string]any:
		return "a table"
	}
	return "a date or time"
}

// Format is text, of kind k as Text gives it, as a TOML value: a string
// in double quotes, a number and a bool bare, a list of strings by
// commas.
func Format(k Kind, text string) string {
	switch k {
	case Int, Bool:
		return text
	case List:
		qs := []string{}
		for s := range strings.SplitSeq(text, ",") {
			if s != "" {
				qs = append(qs, Quote(s))
			}
		}
		return "[" + strings.Join(qs, ", ") + "]"
	}
	return Quote(text)
}

// Quote is s as a TOML basic string, in double quotes.
func Quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Line is the line (1-based) of the file b that sets the top-level key,
// 0 if none does.
func Line(b []byte, key string) int {
	re := keyLine(key)
	for n, l := range Lines(b) {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "[") {
			if strings.TrimSpace(strings.Trim(t, "[]")) == key {
				return n + 1 // key is this table
			}
			return 0 // a table: no top-level keys after it
		}
		if re.MatchString(l) {
			return n + 1
		}
	}
	return 0
}

// keyLine matches a line that sets key: key = …, also with key quoted.
func keyLine(key string) *regexp.Regexp {
	k := regexp.QuoteMeta(key)
	return regexp.MustCompile(`^\s*(` + k + `|"` + k + `"|'` + k + `')\s*=`)
}

// Lines splits b into its lines, without the line ends (\n, \r\n).
func Lines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	ls := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	for i, l := range ls {
		ls[i] = strings.TrimSuffix(l, "\r")
	}
	return ls
}

// Set returns the file b with key set to value (a TOML value, Format's):
// its line gets the new value, the spacing before it kept (a comment
// after the old value goes with it); else key = value is added as the
// last line. The rest stays as it is. It checks neither key nor value.
func Set(b []byte, key, value string) []byte {
	at := Line(b, key)
	end := lineEnd(b)
	if at == 0 {
		s := string(b)
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += end
		}
		return []byte(s + key + " = " + value + end)
	}
	ls := strings.SplitAfter(string(b), "\n")
	l := ls[at-1]
	le := l[len(strings.TrimRight(l, "\r\n")):]
	l = strings.TrimSuffix(l, le)
	i := strings.Index(l, "=") + 1
	space := len(l[i:]) - len(strings.TrimLeft(l[i:], " \t"))
	ls[at-1] = l[:i+space] + value + le
	return []byte(strings.Join(ls, ""))
}

// Unset returns the file b without the line that sets key, the rest as
// it is; removed is its number (1-based), 0 if no line did.
func Unset(b []byte, key string) (out []byte, removed int) {
	at := Line(b, key)
	if at == 0 {
		return b, 0
	}
	ls := strings.SplitAfter(string(b), "\n")
	return []byte(strings.Join(append(ls[:at-1:at-1], ls[at:]...), "")), at
}

// lineEnd is the line end of b: \r\n if its first line has it, else \n.
func lineEnd(b []byte) string {
	if i := strings.IndexByte(string(b), '\n'); i > 0 && b[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}
