package asks

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// FuzzRead: an asks file (the bridge and vmchamp filter write it, but it
// is a file in the user's state) reads or fails, never panics; one that
// reads, written as Update writes it, reads again the same; Add never
// makes an open ask beyond MaxOpen nor a second of a key open already,
// a rule asked again with its key (written otherwise) is the same ask,
// a rule just denied is not asked again, Decide ends just the open ask
// it answers (not one of the same rule asked at another time), Drop
// all.
func FuzzRead(f *testing.F) {
	for _, s := range []string{
		`{"asks":[]}`,
		`{"asks":[{"rule":"allow name/https pypi.org:@https","why":"pip","asked":"2026-12-01T10:00:00Z","state":"open"}]}`,
		`{"asks":[{"rule":"a","asked":"2026-12-01T10:00:00Z","state":"denied","decided":"2026-12-01T10:05:00Z"},{"rule":"b","asked":"2026-12-01T10:06:00Z","state":"allowed","decided":"2026-12-01T10:07:00Z","until_stop":true}]}`,
		`{"asks":[{"rule":"a","state":"open"},{"rule":"b","state":"open"}]}`,
		`{"asks":null}`,
		tenOpen(),
		`[]`,
	} {
		f.Add([]byte(s), "allow ip/tcp 1.2.3.4:22", "", true, false)
		f.Add([]byte(s), "allow  ip/tcp 1.2.3.4:22", "allow ip/tcp 1.2.3.4/32:22", false, false)
	}
	now := time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, b []byte, rule, key string, allowed, untilStop bool) {
		path := filepath.Join(t.TempDir(), "asks.json")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		fl, err := Read(path)
		if err != nil {
			return
		}
		if err := Update(path, func(*File) error { return nil }); err != nil {
			t.Fatalf("%q: Update: %v", b, err)
		}
		fl2, err := Read(path)
		if err != nil {
			t.Fatalf("%q: written again, it does not read: %v", b, err)
		}
		if !sameFile(fl, fl2) {
			t.Fatalf("%q: %+v, written and read again %+v", b, fl, fl2)
		}
		opens := func() int {
			n := 0
			for _, a := range fl.Asks {
				if a.State == Open {
					n++
				}
			}
			return n
		}
		before := opens()
		hadKey := fl.open(key) != nil
		_, isNew, err := fl.Add(rule, key, "why", now)
		after := opens()
		if isNew && (after > MaxOpen || after != before+1 || hadKey) || !isNew && after != before {
			t.Fatalf("%q: Add(%q, %q): %d open asks, then %d (new %v, %v)", b, rule, key, before, after, isNew, err)
		}
		if isNew && key != "" { // the bridge always gives the key (egress.Rule.Key)
			if _, again, err := fl.Add(rule+" ", key, "why", now); err != nil || again {
				t.Fatalf("%q: Add(%q, %q) again, written otherwise: new %v, %v", b, rule, key, again, err)
			}
		}
		if o := fl.Opens(); len(o) > 0 {
			a := o[len(o)-1]
			n := opens()
			if fl.Decide(a.Rule, a.Asked.Add(time.Nanosecond), allowed, untilStop, now) {
				t.Fatalf("%q: Decide(%q) of an ask asked at another time: true", b, a.Rule)
			}
			if !fl.Decide(a.Rule, a.Asked, allowed, untilStop, now) {
				t.Fatalf("%q: Decide(%q) of the open ask: false", b, a.Rule)
			}
			if opens() != n-1 {
				t.Fatalf("%q: Decide(%q): %d open asks, then %d", b, a.Rule, n, opens())
			}
			if !allowed && a.Key != "" && fl.open(a.Key) == nil {
				var de *DeniedError
				if _, _, err := fl.Add(a.Rule, a.Key, "again", now); !errors.As(err, &de) {
					t.Fatalf("%q: %q denied, asked again: %v", b, a.Rule, err)
				}
			}
		}
		fl.Drop()
		if opens() != 0 {
			t.Fatalf("%q: an open ask after Drop", b)
		}
	})
}

// sameFile compares two reads of a file by what JSON keeps (times
// without their monotonic part and location).
func sameFile(a, b File) bool {
	if len(a.Asks) != len(b.Asks) {
		return false
	}
	for i := range a.Asks {
		x, y := a.Asks[i], b.Asks[i]
		if !x.Asked.Equal(y.Asked) || !x.Decided.Equal(y.Decided) {
			return false
		}
		x.Asked, y.Asked, x.Decided, y.Decided = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		if !reflect.DeepEqual(x, y) {
			return false
		}
	}
	return true
}

// FuzzStripUntilStop: StripUntilStop takes out whole lines only, the
// lines it says (in order), and only allow rules noted as until stop:
// the rest stays as it was, and a second strip takes nothing.
func FuzzStripUntilStop(f *testing.F) {
	for _, s := range []string{
		"allow name/https a.b:@https # " + Note("web", true) + "\nallow ip/tcp 1.2.3.4:22\n",
		"# allow name/https a.b:@https # " + Note("web", true) + "\n",
		"deny name/https a.b:@https # " + Note("web", true) + "\n",
		"allow name/https a.b:@https # " + Note("web", false) + "\n",
		"ALLOW x # asked by y · until stop",
		"allow x # asked by y · until stop\r\nallow z\n",
		"",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		out, gone := StripUntilStop([]byte(src))
		lines := strings.SplitAfter(src, "\n")
		var kept strings.Builder
		var took []string
		for _, l := range lines {
			if untilStopLine(l) {
				took = append(took, strings.TrimRight(l, "\n"))
				if !strings.Contains(strings.ToLower(l), "allow") || !strings.Contains(l, NoteUntilStop) {
					t.Fatalf("%q: takes %q", src, l)
				}
				continue
			}
			kept.WriteString(l)
		}
		if string(out) != kept.String() || !reflect.DeepEqual(gone, took) {
			t.Fatalf("%q: out %q gone %q", src, out, gone)
		}
		if out2, gone2 := StripUntilStop(out); string(out2) != string(out) || gone2 != nil {
			t.Fatalf("%q: a second strip takes %q", src, gone2)
		}
	})
}

// tenOpen is a file with MaxOpen open asks (a seed: the next is
// refused).
func tenOpen() string {
	var as []string
	for i := range MaxOpen {
		as = append(as, fmt.Sprintf(`{"rule":"allow name/https a%d.example:443","key":"k%d","asked":"2026-12-01T10:0%d:00Z","state":"open"}`, i, i, i))
	}
	return `{"asks":[` + strings.Join(as, ",") + `]}`
}
