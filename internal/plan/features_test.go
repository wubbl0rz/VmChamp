package plan

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

func testSet() FeatureSet {
	return FeatureSet{
		{Name: "build", Hash: "b1", Engine: 1},
		{Name: "search", Hash: "s1", Raw: []byte("summary = \"x\"\n"), Engine: 1},
	}
}

func TestLayerKeys(t *testing.T) {
	a := LayerPrekey("sha256:base", testSet())
	other := testSet()
	other[1].Hash = "s2"
	eng := testSet()
	eng[0].Engine, eng[1].Engine = 2, 2
	for what, k := range map[string]string{
		"base":     LayerPrekey("sha256:other", testSet()),
		"manifest": LayerPrekey("sha256:base", other),
		"engine":   LayerPrekey("sha256:base", eng),
		"features": LayerPrekey("sha256:base", testSet()[:1]),
	} {
		if k == a {
			t.Errorf("%s: same prekey", what)
		}
	}
	if LayerPrekey("sha256:base", testSet()) != a {
		t.Error("not stable")
	}
	k := LayerKey(a, map[string]string{"docker": "docker-ce"})
	if k == LayerKey(a, map[string]string{"docker": "docker.io"}) || k == LayerKey(a, nil) || k != LayerKey(a, map[string]string{"docker": "docker-ce"}) {
		t.Error("key and sources")
	}
	// A layer made anew (start --recreate) has a key of its own, one
	// per time it was made.
	f := FreshLayerKey(k, "2026-12-06T10:00:00Z")
	if f == k || f == FreshLayerKey(k, "2026-12-06T10:00:01Z") || f != FreshLayerKey(k, "2026-12-06T10:00:00Z") {
		t.Error("fresh key")
	}
}

func TestMachineHashFeatures(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "max", UID: 1000, GID: 1000}
	none := MachineHash(p, Debian, Host{}, true, nil)
	one := MachineHash(p, Debian, Host{}, true, testSet()[:1])
	two := MachineHash(p, Debian, Host{}, true, testSet())
	changed := testSet()
	changed[1].Hash = "s2"
	if none == one || one == two || two == MachineHash(p, Debian, Host{}, true, changed) {
		t.Error("features do not count")
	}
}

func TestLayerScript(t *testing.T) {
	s := LayerScript("max", InfoKindVM, testSet())
	b64 := base64.StdEncoding.EncodeToString([]byte("summary = \"x\"\n"))
	for _, want := range []string{
		"printf '%s' '" + b64 + "' | base64 -d > '/etc/vmchamp/features/search.toml'",
		GuestBin + " internal guest install --user='max' --kind='vm' -- build search",
		`find /home /root -xdev -cnewer "$m"`,
		LayerHomeWrite,
		layerMark + "applied",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in\n%s", want, s)
		}
	}
	if strings.Contains(s, "build.json") {
		t.Error("a built-in's manifest written")
	}
}

func TestParseLayerInfo(t *testing.T) {
	osr := "ID=debian\nVERSION_ID=\"13\"\n"
	applied := `{"engine": 1, "features": {"docker": {"hash": "x", "source": "docker-ce"}, "build": {"hash": "y"}}}`
	out := "noise\n" + layerMark + "os-release " + base64.StdEncoding.EncodeToString([]byte(osr)) + "\r\n" +
		"step " + layerMark + "applied " + base64.StdEncoding.EncodeToString([]byte(applied)) + "\n"
	li, err := ParseLayerInfo(out)
	if err != nil {
		t.Fatal(err)
	}
	if li.OSRelease != osr || len(li.Sources) != 1 || li.Sources["docker"] != "docker-ce" {
		t.Errorf("info %+v", li)
	}
	if back, ok := ParseTargetText(TargetText(osr)); !ok || back != osr {
		t.Errorf("target %q", back)
	}
	if _, err := ParseLayerInfo("nothing"); err == nil {
		t.Error("no info taken")
	}
}

func TestSetupUserFeatures(t *testing.T) {
	s := Setup(Machine{User: "max", UserFeatures: map[string][]byte{"search": []byte("{}")}})
	if !strings.Contains(s, "rm -f /etc/vmchamp/features/*.toml") || !strings.Contains(s, "> '/etc/vmchamp/features/search.toml'") {
		t.Errorf("setup:\n%s", s)
	}
}
