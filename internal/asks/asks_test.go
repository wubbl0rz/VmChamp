package asks

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

var t0 = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

// One open ask at a time: a second rule is refused, the same one again is
// the same ask (no second notice).
func TestOneOpenAsk(t *testing.T) {
	var f File
	if _, isNew, err := f.Add("allow name/https pypi.org:443", "allow name/https pypi.org:443", "pip", t0); err != nil || !isNew {
		t.Fatalf("first ask: new %v, %v", isNew, err)
	}
	if _, isNew, err := f.Add("allow name/https pypi.org:443", "allow name/https pypi.org:443", "again", t0.Add(time.Second)); err != nil || isNew {
		t.Fatalf("same ask again: new %v, %v; want the open one", isNew, err)
	}
	if _, _, err := f.Add("allow name/https npmjs.org:443", "allow name/https npmjs.org:443", "npm", t0.Add(2*time.Second)); !errors.Is(err, ErrBusy) {
		t.Fatalf("second rule while one is open: %v, want ErrBusy", err)
	}
	if !f.Decide("allow name/https pypi.org:443", true, true, t0.Add(time.Minute)) {
		t.Fatal("Decide found no open ask")
	}
	if _, isNew, err := f.Add("allow name/https npmjs.org:443", "allow name/https npmjs.org:443", "npm", t0.Add(2*time.Minute)); err != nil || !isNew {
		t.Fatalf("after the decision: new %v, %v", isNew, err)
	}
}

// A denied rule is not asked again for DeniedFor; then it may be.
func TestDeniedNotAgain(t *testing.T) {
	var f File
	rule := "allow name/https evil.example:443"
	f.Add(rule, rule, "", t0)
	f.Decide(rule, false, false, t0)
	var de *DeniedError
	if _, _, err := f.Add(rule, rule, "", t0.Add(DeniedFor-time.Second)); !errors.As(err, &de) {
		t.Fatalf("asked again within DeniedFor: %v, want a DeniedError", err)
	}
	if _, isNew, err := f.Add(rule, rule, "", t0.Add(DeniedFor)); err != nil || !isNew {
		t.Fatalf("after DeniedFor: new %v, %v", isNew, err)
	}
}

// ASK-2: a denied rule written another way is the same rule: still denied.
func TestDeniedNotAgainOtherSpelling(t *testing.T) {
	srcs := []egress.GroupSource{egress.Shipped(nil, "")}
	key := func(s string) (string, string) {
		r, err := egress.ParseRule(s, srcs)
		if err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		return r.Text, r.Key()
	}
	for _, first := range []string{"allow name/https evil.com:443", "allow name/https evil.com:@https"} {
		var f File
		rule, k := key(first)
		f.Add(rule, k, "", t0)
		if !f.Decide(rule, false, false, t0) {
			t.Fatalf("%s: not decided", first)
		}
		for _, v := range []string{
			"allow name/https evil.com:443",
			"allow name/https evil.com.:443",
			"allow name/https EVIL.com:443",
			"allow name/https evil.com:0443",
			"allow name/https evil.com:00443",
			"allow name/https evil.com:443-443",
			"allow name/https evil.com:0443-443",
			"allow name/https evil.com:@https",
			"allow name/https evil.com.:@https",
		} {
			rule, k := key(v)
			var de *DeniedError
			if _, _, err := f.Add(rule, k, "", t0.Add(time.Minute)); !errors.As(err, &de) {
				t.Errorf("denied %q, asked %q: %v, want a DeniedError", first, v, err)
			}
		}
		other, k := key("allow name/https evil.com:8443")
		if _, isNew, err := f.Add(other, k, "", t0.Add(time.Minute)); err != nil || !isNew {
			t.Errorf("another port: new %v, %v", isNew, err)
		}
	}
}

func TestDecideOnlyOpen(t *testing.T) {
	var f File
	if f.Decide("allow name/https a.example:443", true, false, t0) {
		t.Fatal("Decide without an ask")
	}
	f.Add("allow name/https a.example:443", "allow name/https a.example:443", "", t0)
	if f.Decide("allow name/https b.example:443", true, false, t0) {
		t.Fatal("Decide of another rule")
	}
	if !f.Drop() || f.Open() != nil {
		t.Fatal("Drop left the open ask")
	}
}

func TestUpdateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.ask")
	err := Update(path, func(f *File) error {
		_, _, err := f.Add("allow name/https pypi.org:443", "allow name/https pypi.org:443", "pip install", t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	f, err := Read(path)
	if err != nil || f.Open() == nil || f.Open().Why != "pip install" {
		t.Fatalf("read back %+v, %v", f, err)
	}
	if err := Update(path, func(*File) error { return ErrBusy }); !errors.Is(err, ErrBusy) {
		t.Fatalf("fn's error: %v", err)
	}
}

// Only rules allowed until stop go at the stop, on or off; the rest of
// the file stays byte for byte.
func TestStripUntilStop(t *testing.T) {
	in := "# my rules\n" +
		"allow name/https github.com:@https  # CI\n" +
		"allow name/https pypi.org:@https  # " + Note("app", true) + "\n" +
		"# allow name/https npmjs.org:@https  # " + Note("app", true) + "\n" +
		"allow name/https crates.io:@https  # " + Note("app", false) + "\n" +
		"deny name/https bad.example:@https  # " + Note("app", true) + "\n" +
		"# asked by app · until stop\n"
	want := "# my rules\n" +
		"allow name/https github.com:@https  # CI\n" +
		"allow name/https crates.io:@https  # " + Note("app", false) + "\n" +
		"deny name/https bad.example:@https  # " + Note("app", true) + "\n" +
		"# asked by app · until stop\n"
	got, gone := StripUntilStop([]byte(in))
	if string(got) != want || len(gone) != 2 {
		t.Fatalf("got %d gone:\n%s", len(gone), got)
	}
	if same, gone := StripUntilStop([]byte(want)); string(same) != want || gone != nil {
		t.Fatal("a file without such rules changed")
	}
}

func TestPruneKeepsLast(t *testing.T) {
	var f File
	for i, r := range []string{"allow name/https a.example:443", "allow name/https b.example:443"} {
		f.Add(r, r, "", t0.Add(time.Duration(i)*time.Minute))
		f.Decide(r, true, false, t0.Add(time.Duration(i)*time.Minute))
	}
	f.prune(t0.Add(3 * keepFor))
	if len(f.Asks) != 1 || f.Last().Rule != "allow name/https b.example:443" {
		t.Fatalf("after prune: %+v", f.Asks)
	}
}
