package bridge

import (
	"strings"
	"testing"
)

// A net ask carries a rule of printable ASCII up to MaxAskRule and a why
// up to MaxAskWhyIn; anything else is refused before the host reads it.
func TestParseAsk(t *testing.T) {
	rule := "allow name/https pypi.org:@https"
	req, err := Parse(Prefix + "net ask " + b64(rule) + " " + b64("pip install") + " 42")
	if err != nil || req.Net != NetAsk || req.Rule != rule || req.Text != "pip install" || req.ID != "42" {
		t.Fatalf("%+v, %v", req, err)
	}
	if req, err := Parse(Prefix + "net ask " + b64(rule) + " - 42"); err != nil || req.Text != "" {
		t.Fatalf("no why: %+v, %v", req, err)
	}
	if req, err := Parse(Prefix + "net asked 7"); err != nil || req.Net != NetAsked {
		t.Fatalf("asked: %+v, %v", req, err)
	}
	for _, bad := range []string{
		"net ask " + b64("allow name/https p\x1bypi.org:443") + " - 1",
		"net ask " + b64("allow name/https pÿpi.org:443") + " - 1",
		"net ask " + b64("allow name/https "+strings.Repeat("a", MaxAskRule)) + " - 1",
		"net ask " + b64("   ") + " - 1",
		"net ask " + b64(rule) + " " + b64(strings.Repeat("x", MaxAskWhyIn+1)) + " 1",
		"net ask !!! - 1",
		"net ask " + b64(rule) + " 1",
		"net asked x 1",
		"net decide " + b64(rule) + " 1",
	} {
		if req, err := Parse(Prefix + bad); err == nil {
			t.Errorf("%q: taken as %+v", bad, req)
		}
	}
}

func TestAskWhy(t *testing.T) {
	if got := AskWhy("a\x1b[31mb‮c\n d"); got != "a[31mbc d" {
		t.Errorf("got %q", got)
	}
	if got := AskWhy(strings.Repeat("é", 500)); len([]rune(got)) != MaxAskWhy {
		t.Errorf("%d runes", len([]rune(got)))
	}
}
