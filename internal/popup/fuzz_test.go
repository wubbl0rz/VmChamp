package popup

import (
	"bytes"
	"encoding/json"
	"image"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// FuzzReadRequest: whatever comes on stdin, ReadRequest reads a checked
// Request or fails, never panics. One it takes has a title that starts
// with "vmchamp · " and is one line; all its text as drawn (Paragraphs,
// Line) is valid UTF-8 without control, format or blank runes and
// within its length; its layout keeps the buttons in the window.
func FuzzReadRequest(f *testing.F) {
	for _, q := range []Request{
		{Machine: "web", Text: "Build done", Buttons: []Button{{"ok", "OK"}}},
		{Machine: "m", Label: "gh-token", Text: "x‮y\r\nz\x1b[31m", Buttons: []Button{{"once", "Allow once"}, {"deny", "Deny"}}, Focus: "deny", TimeoutSec: 60, Input: &Input{Hidden: true, Placeholder: "token"}},
		{Machine: "​", Buttons: []Button{{"a", " "}}},
		{Machine: strings.Repeat("é", 50), Text: strings.Repeat("W ", 1000), Buttons: []Button{{"a", strings.Repeat("W", 30)}, {"b", "b"}, {"c", "c"}, {"d", "d"}}},
	} {
		b, _ := json.Marshal(q)
		f.Add(b)
	}
	f.Add([]byte(`{"machine":"m","text":"","buttons":[{"id":"ok","label":"OK"}],"x":1}`))
	f.Add([]byte(`{"machine":"m","buttons":[{"id":"ok","label":"OK"}]}{}`))
	f.Add([]byte(`{"machine":"m","buttons":[{"id":"ok","label":"OK"}],"timeout_sec":-1}`))
	fs, err := newFaces(1)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		q, err := ReadRequest(bytes.NewReader(b))
		if err != nil {
			return
		}
		title := q.Title()
		if !strings.HasPrefix(title, "vmchamp · ") || strings.ContainsAny(title, "\n\r") {
			t.Fatalf("title %q", title)
		}
		check := func(s string, n int) {
			if !utf8.ValidString(s) || n > 0 && utf8.RuneCountInString(s) > n {
				t.Fatalf("%q", s)
			}
			for i, r := range s {
				if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || blankRune(r) || i == 0 && unicode.Is(unicode.M, r) {
					t.Fatalf("%q: %U at %d", s, r, i)
				}
			}
		}
		check(Line(q.Machine, MaxName), MaxName)
		check(Line(q.Label, MaxName), MaxName)
		for _, p := range Paragraphs(q.Text) {
			check(p, 0)
		}
		for _, bt := range q.Buttons {
			check(Line(bt.Label, MaxButton), MaxButton)
		}
		if q.Timeout() <= 0 || q.Timeout() > MaxTimeout {
			t.Fatalf("timeout %v", q.Timeout())
		}
		if i := q.FocusIndex(); i < 0 || i >= len(q.Buttons) {
			t.Fatalf("focus %d", i)
		}
		l := newLayout(q, fs, 1)
		win := image.Rect(0, 0, l.W, l.H)
		for i, r := range l.Buttons {
			if !r.In(win) {
				t.Fatalf("button %d %v outside %v", i, r, win)
			}
		}
		if lines := len(l.Texts); lines > MaxTextLine+4 {
			t.Fatalf("%d texts", lines)
		}
	})
}
