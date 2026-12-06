package ui

import (
	"bufio"
	"context"
	"strings"
	"testing"
)

func TestField(t *testing.T) {
	ctx := context.Background()
	in := func(s string) *bufio.Reader { return bufio.NewReader(strings.NewReader(s)) }
	var out strings.Builder
	// "?" shows the help and asks again; Enter is the default.
	if a, err := Field(ctx, in("?\n\n"), &out, "Name", "foo", "the help"); err != nil || a != "foo" {
		t.Errorf("Field = %q, %v", a, err)
	}
	if !strings.Contains(out.String(), "  the help\n") || !strings.Contains(out.String(), "    Name       foo ›") {
		t.Errorf("Field wrote %q", out.String())
	}
	// A bad answer is an error with the help, then "n" is no.
	out.Reset()
	if ok, err := FieldYes(ctx, in("maybe\nn\n"), &out, "LAN", true, "h"); err != nil || ok {
		t.Errorf("FieldYes = %v, %v", ok, err)
	}
	if !strings.Contains(out.String(), `error: "maybe" is not yes or no`) {
		t.Errorf("FieldYes wrote %q", out.String())
	}
	if ok, err := FieldYes(ctx, in("\n"), &out, "LAN", true, "h"); err != nil || !ok {
		t.Errorf("FieldYes default = %v, %v", ok, err)
	}
}
