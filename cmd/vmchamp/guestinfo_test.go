package main

import (
	"errors"
	"flag"
	"io"
	"testing"
)

// vmchamp-info's argument errors: what follows "error: ".
func TestGuestInfoArgsError(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, ""},
		{[]string{"-v", "--json"}, ""},
		{[]string{"--bogus"}, "unknown option --bogus"},
		{[]string{"x"}, "unexpected argument x"},
		{[]string{"-q=1"}, "unknown option -q"},
	} {
		fl := flag.NewFlagSet("vmchamp-info", flag.ContinueOnError)
		fl.SetOutput(io.Discard)
		fl.Bool("json", false, "")
		fl.Bool("v", false, "")
		err := fl.Parse(c.args)
		if got := guestInfoArgsError(c.args, err, fl.Args()); got != c.want {
			t.Errorf("%q: %q, want %q", c.args, got, c.want)
		}
	}
	fl := flag.NewFlagSet("vmchamp-info", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	if err := fl.Parse([]string{"--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("--help: %v", err)
	}
}
