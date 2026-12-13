package asks

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

var t0 = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

// Up to MaxOpen asks are open at once, one per rule: the same rule
// again is the same ask (not new), one more rule is refused (ErrFull)
// until the user decided one.
func TestSeveralOpenAsks(t *testing.T) {
	var f File
	rule := func(i int) string { return fmt.Sprintf("allow name/https a%d.example:443", i) }
	for i := range MaxOpen {
		if _, isNew, err := f.Add(rule(i), rule(i), "why", t0.Add(time.Duration(i)*time.Second)); err != nil || !isNew {
			t.Fatalf("ask %d: new %v, %v", i, isNew, err)
		}
	}
	if _, isNew, err := f.Add(rule(3), rule(3), "again", t0.Add(time.Minute)); err != nil || isNew {
		t.Fatalf("same ask again: new %v, %v; want the open one", isNew, err)
	}
	if _, _, err := f.Add(rule(MaxOpen), rule(MaxOpen), "one more", t0.Add(time.Minute)); !errors.Is(err, ErrFull) {
		t.Fatalf("ask %d: %v, want ErrFull", MaxOpen+1, err)
	}
	if n := len(f.Opens()); n != MaxOpen {
		t.Fatalf("%d open asks, want %d", n, MaxOpen)
	}
	if !f.Decide(rule(3), t0.Add(3*time.Second), true, true, t0.Add(time.Minute)) {
		t.Fatal("Decide found no open ask")
	}
	if _, isNew, err := f.Add(rule(MaxOpen), rule(MaxOpen), "one more", t0.Add(2*time.Minute)); err != nil || !isNew {
		t.Fatalf("after a decision: new %v, %v", isNew, err)
	}
}

// A rule denied while others of the same batch stay open is not asked
// again (written another way neither) while they are.
func TestDeniedInBatchNotAgain(t *testing.T) {
	var f File
	a, b := "allow name/https a.example:443", "allow name/https b.example:443"
	f.Add(a, a, "", t0)
	f.Add(b, b, "", t0)
	f.Decide(a, t0, false, false, t0.Add(time.Second))
	var de *DeniedError
	if _, _, err := f.Add(a+" ", a, "", t0.Add(2*time.Second)); !errors.As(err, &de) {
		t.Fatalf("denied rule asked again in the batch: %v, want a DeniedError", err)
	}
	if o := f.Opens(); len(o) != 1 || o[0].Rule != b {
		t.Fatalf("open: %+v", o)
	}
}

// A denied rule is not asked again for DeniedFor; then it may be.
func TestDeniedNotAgain(t *testing.T) {
	var f File
	rule := "allow name/https evil.example:443"
	f.Add(rule, rule, "", t0)
	f.Decide(rule, t0, false, false, t0)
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
		if !f.Decide(rule, t0, false, false, t0) {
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
	if f.Decide("allow name/https a.example:443", t0, true, false, t0) {
		t.Fatal("Decide without an ask")
	}
	f.Add("allow name/https a.example:443", "allow name/https a.example:443", "", t0)
	f.Add("allow name/https c.example:443", "allow name/https c.example:443", "", t0)
	if f.Decide("allow name/https b.example:443", t0, true, false, t0) {
		t.Fatal("Decide of another rule")
	}
	if !f.Drop() || len(f.Opens()) != 0 {
		t.Fatal("Drop left open asks")
	}
}

// An answer is to the ask the user saw: the same rule asked again (after
// a stop dropped the first) is another ask, which the old answer does
// not decide.
func TestDecideOnlyTheAskSeen(t *testing.T) {
	var f File
	r := "allow name/https a.example:443"
	f.Add(r, r, "the first why", t0)
	f.Drop()
	f.Add(r, r, "another why", t0.Add(time.Minute))
	if f.Decide(r, t0, true, false, t0.Add(2*time.Minute)) {
		t.Fatal("an answer to the first ask decided the second")
	}
	if !f.Decide(r, t0.Add(time.Minute), true, false, t0.Add(2*time.Minute)) {
		t.Fatal("the second ask not decided")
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
	if o := f.Opens(); err != nil || len(o) != 1 || o[0].Why != "pip install" {
		t.Fatalf("read back %+v, %v", f, err)
	}
	if err := Update(path, func(*File) error { return ErrFull }); !errors.Is(err, ErrFull) {
		t.Fatalf("fn's error: %v", err)
	}
}

// Many asks at once (the bridge serves each in its own goroutine) and a
// save deciding some: under the lock none is lost and never more than
// MaxOpen are open. Without the lock in Update, writes overwrite each
// other: more asks succeed than the file keeps.
func TestUpdateConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.ask")
	rule := func(i int) string { return fmt.Sprintf("allow name/https a%d.example:443", i) }
	const n = 3 * MaxOpen
	var wg sync.WaitGroup
	ok := make(chan string, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := Update(path, func(f *File) error {
				_, _, err := f.Add(rule(i), rule(i), "why", t0)
				return err
			})
			switch {
			case err == nil:
				ok <- rule(i)
			case !errors.Is(err, ErrFull):
				t.Error(err)
			}
		}()
		if i == MaxOpen { // the user saves meanwhile: denies what is open by then
			wg.Add(1)
			go func() {
				defer wg.Done()
				Update(path, func(f *File) error {
					for _, a := range f.Opens() {
						f.Decide(a.Rule, a.Asked, false, false, t0)
					}
					return nil
				})
			}()
		}
	}
	wg.Wait()
	close(ok)
	f, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Opens()) > MaxOpen {
		t.Fatalf("%d open", len(f.Opens()))
	}
	for r := range ok {
		if f.Of(r) == nil {
			t.Fatalf("%s was asked but is not in the file", r)
		}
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
		f.Decide(r, t0.Add(time.Duration(i)*time.Minute), true, false, t0.Add(time.Duration(i)*time.Minute))
	}
	f.prune(t0.Add(3 * keepFor))
	if len(f.Asks) != 1 || f.Last().Rule != "allow name/https b.example:443" {
		t.Fatalf("after prune: %+v", f.Asks)
	}
}
