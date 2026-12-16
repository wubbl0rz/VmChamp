package engine

import (
	"errors"
	"strings"
	"testing"
)

// onHost makes hostOS goos for the test.
func onHost(t *testing.T, goos string) {
	old := hostOS
	hostOS = goos
	t.Cleanup(func() { hostOS = old })
}

// linuxTexts skips a test of Linux wording and sockets on a Mac (the
// TestMac tests cover the Mac's).
func linuxTexts(t *testing.T) {
	if OnMac() {
		t.Skip("Linux texts and sockets; TestMac* cover the Mac's")
	}
}

// On a Mac the engines' own sockets are found without DOCKER_HOST, Colima's
// first; Linux keeps its list.
func TestMacSockets(t *testing.T) {
	home := "/Users/u"
	getenv := func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}
	for _, c := range []struct {
		have []string
		want string
	}{
		{[]string{home + "/.colima/default/docker.sock", home + "/.orbstack/run/docker.sock"}, "unix://" + home + "/.colima/default/docker.sock"},
		{[]string{home + "/.orbstack/run/docker.sock"}, "unix://" + home + "/.orbstack/run/docker.sock"},
		{[]string{home + "/.docker/run/docker.sock"}, "unix://" + home + "/.docker/run/docker.sock"},
	} {
		old := defaultSockets
		defaultSockets = socketsFor("darwin")
		exists := func(p string) bool {
			for _, h := range c.have {
				if h == p {
					return true
				}
			}
			return false
		}
		ep, err := ResolveEndpoint(getenv, exists)
		defaultSockets = old
		if err != nil || ep.Host != c.want || ep.Source != defaultSource {
			t.Errorf("%v: %+v %v, want %s", c.have, ep, err, c.want)
		}
	}
	if s := socketsFor("linux"); s[0] != "/var/run/docker.sock" || len(s) != 5 {
		t.Errorf("linux sockets changed: %v", s)
	}
	if !strings.Contains(noEngineText("darwin"), "Colima or OrbStack") || strings.Contains(noEngineText("linux"), "Colima") {
		t.Errorf("no-engine texts: %q / %q", noEngineText("darwin"), noEngineText("linux"))
	}
}

// The Mac app behind a socket, and how to start it.
func TestMacProduct(t *testing.T) {
	onHost(t, "darwin")
	for _, c := range []struct{ host, product, start string }{
		{"unix:///Users/u/.colima/default/docker.sock", "Colima", "start it: colima start"},
		{"unix:///Users/u/.colima/work/docker.sock", "Colima", "start it: colima start -p work"},
		{"unix:///Users/u/.orbstack/run/docker.sock", "OrbStack", "start it: orbctl start"},
		{"unix:///Users/u/.docker/run/docker.sock", "Docker Desktop", "start it: open -a Docker"},
		{"unix:///var/run/docker.sock", "", "start it"},
	} {
		ep := Endpoint{Host: c.host}
		if p := Product(c.host); p != c.product {
			t.Errorf("%s: product %q, want %q", c.host, p, c.product)
		}
		if h := StartHint(ep); h != c.start {
			t.Errorf("%s: start hint %q, want %q", c.host, h, c.start)
		}
	}
	c := Candidate{Endpoint: Endpoint{Host: "unix:///Users/u/.orbstack/run/docker.sock", Kind: KindDocker}, Version: "docker 29.8.2"}
	if n := c.Name(); n != "docker 29.8.2 in OrbStack" {
		t.Errorf("name %q", n)
	}
	onHost(t, "linux")
	if p := Product("unix:///home/u/.docker/run/docker.sock"); p != "" {
		t.Errorf("linux product %q", p)
	}
	if n := c.Name(); n != "docker 29.8.2" {
		t.Errorf("linux name %q", n)
	}
}

// Setup on a Mac: no Podman row of its own, Mac words for a missing engine.
func TestMacEngineChoices(t *testing.T) {
	onHost(t, "darwin")
	none := func(string) (string, error) { return "", errors.New("no") }
	colima := func(p string) (string, error) {
		if p == "colima" {
			return "/opt/homebrew/bin/colima", nil
		}
		return "", errors.New("no")
	}
	down := []probeFail{{Endpoint{Host: "unix:///Users/u/.orbstack/run/docker.sock"}, errors.New("refused")}}
	for i, c := range []struct {
		fails      []probeFail
		look       func(string) (string, error)
		want, hint string
	}{
		{nil, none, "docker not installed", "brew install colima docker"},
		{nil, colima, "docker not running", "Colima is installed, but not running: start it with colima start"},
		{down, none, "docker not running", "orbctl start"},
	} {
		cs := engineChoices(nil, c.fails, c.look)
		if got := describe(cs); got != c.want || !strings.Contains(cs[0].Hint, c.hint) {
			t.Errorf("%d: %s (%s), want %s (%s)", i, got, cs[0].Hint, c.want, c.hint)
		}
	}
}

// No vm backend on a Mac yet: a reason that says so, no kvm words.
func TestMacNoVMs(t *testing.T) {
	onHost(t, "darwin")
	if r := noVMsReason("no /dev/kvm", false, DetectVMHost); r != macNoVMs {
		t.Errorf("reason %q", r)
	}
	if VMBackendHere() || RootIsHostRoot() {
		t.Error("a Mac has no vm backend and no host root through engines")
	}
	if h := noMachinesHintFor("darwin"); strings.Contains(h, "kvm") || !strings.Contains(h, "Colima") {
		t.Errorf("hint %q", h)
	}
	if s := noMachinesText("darwin"); strings.Contains(s, "kvm") {
		t.Errorf("text %q", s)
	}
}
