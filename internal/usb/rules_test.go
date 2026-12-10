package usb

import (
	"slices"
	"strings"
	"testing"
)

func TestUpdateRules(t *testing.T) {
	ant := Spec{Vendor: 0x0fcf, Product: 0x1009, Serial: "A1"}
	ftdi := Spec{Vendor: 0x0403, Product: 0x6010}
	all := func(Spec) bool { return true }
	out, added, removed, changed := UpdateRules("", "max", []Spec{ant, ftdi}, all)
	if !changed || len(added) != 2 || removed != nil {
		t.Fatalf("add: %v %v %v", added, removed, changed)
	}
	if !strings.Contains(out, "# vmchamp max 0fcf:1009:A1\n"+SpecRule(ant, "max")+"\n") {
		t.Errorf("no ANT entry:\n%s", out)
	}
	// Someone else's entry and a line of their own stay.
	out, _, _, _ = UpdateRules(out+"\nSUBSYSTEM==\"usb\", MODE=\"0666\"\n", "eve", []Spec{ant}, all)
	if _, _, _, again := UpdateRules(out, "max", []Spec{ant}, all); again {
		t.Error("an entry there already is added again")
	}
	out, added, removed, changed = UpdateRules(out, "max", nil, func(s Spec) bool { return s == ftdi })
	if !changed || added != nil || !slices.Equal(removed, []Spec{ant}) {
		t.Fatalf("take back: %v %v %v", added, removed, changed)
	}
	gs, other := ParseRules(out)
	var got []string
	for _, g := range gs {
		got = append(got, g.User+" "+g.Spec.String())
	}
	if !slices.Equal(got, []string{"max 0403:6010", "eve 0fcf:1009:A1"}) || !slices.Equal(other, []string{`SUBSYSTEM=="usb", MODE="0666"`}) {
		t.Errorf("entries %q, other %q:\n%s", got, other, out)
	}
	// Round trip: the title is not taken for a line of its own.
	if again := FormatRules(ParseRules(out)); again != out {
		t.Errorf("round trip:\n%s\n---\n%s", out, again)
	}
	if _, _, _, changed := UpdateRules(out, `x", RUN+="/bin/sh`, []Spec{ant}, all); changed {
		t.Error("an odd user name changed the file")
	}
}
