package ui

import (
	"strings"
	"testing"
)

// A Find Sub: typing searches (space still toggles), Backspace and Esc
// take it back, a search that finds nothing leaves the rows alone.
func TestFormSubFind(t *testing.T) {
	on := map[string]bool{}
	dev := func(name, note string) Row {
		return Row{Label: name, Note: func() string { return note },
			Value: func() string { return map[bool]string{true: "yes", false: "no"}[on[name]] },
			Move:  func(int) { on[name] = !on[name] }}
	}
	f := newForm([]Row{{Label: "devices", Value: func() string { return "" }, Find: true,
		Sub: []Row{{Heading: "usb"}, dev("ANT USB-m Stick", "0fcf:1009"), dev("FT2232H", "0403:6010"), dev("Pixel 8", "18d1:4ee7")}}})
	f.width = 100
	f.key("enter")
	for _, k := range []string{"f", "t", "2"} {
		f.key(k)
	}
	frame := strings.Join(f.frame(false), "\n")
	if !strings.Contains(frame, "FT2232H") || strings.Contains(frame, "ANT USB-m") || strings.Contains(frame, "Pixel") {
		t.Fatalf("search ft2 shows:\n%s", frame)
	}
	if f.key(" "); !on["FT2232H"] || on["ANT USB-m Stick"] {
		t.Fatalf("space toggled %v", on)
	}
	f.key("back")
	if f.sub.search != "ft" {
		t.Fatalf("backspace: search %q", f.sub.search)
	}
	for _, k := range []string{"x", "x"} {
		f.key(k)
	}
	if frame := strings.Join(f.frame(false), "\n"); !strings.Contains(frame, "nothing found") {
		t.Fatalf("no match:\n%s", frame)
	}
	if f.key(" "); len(on) != 1 {
		t.Fatalf("space with nothing found toggled %v", on)
	}
	if f.key("esc"); f.sub == nil || f.sub.search != "" {
		t.Fatal("Esc should drop the search first, the Sub stays")
	}
	if frame := strings.Join(f.frame(false), "\n"); !strings.Contains(frame, "Pixel 8") || !strings.Contains(frame, "type to find") {
		t.Fatalf("after Esc:\n%s", frame)
	}
	if f.key("esc"); f.sub != nil {
		t.Fatal("the second Esc closes the Sub")
	}
}
