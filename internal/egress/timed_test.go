package egress

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTimedFileFormat(t *testing.T) {
	ts := []TimedRule{
		{Until: time.Unix(2000, 0), Text: "allow name/https a.example:@https"},
		{Until: time.Unix(1000, 0), Text: "allow ip/tcp 10.0.0.1/32:22"},
	}
	b := FormatTimed(ts)
	if !strings.HasPrefix(string(b), TimedHeader+"\n") {
		t.Fatalf("no header: %q", b)
	}
	got := ParseTimed(append(b, []byte("bad line\n-5 allow x\n\n123\n")...))
	if len(got) != 2 || got[0] != ts[0] || got[1] != ts[1] {
		t.Fatalf("ParseTimed = %+v", got)
	}
	if a := ActiveTimed(got, time.Unix(1500, 0)); len(a) != 1 || a[0] != ts[0] {
		t.Errorf("ActiveTimed = %+v", a)
	}
	if a := ActiveTimed(got, time.Unix(2000, 0)); len(a) != 0 {
		t.Errorf("ActiveTimed at the end = %+v, want none (the end is out)", a)
	}
	for s, want := range map[string]int{"t1": 1, "T12": 12, "t0": 0, "t": 0, "1": 0, "t01": 0, "tx": 0} {
		if got := ParseTimedRef(s); got != want {
			t.Errorf("ParseTimedRef(%s) = %d, want %d", s, got, want)
		}
	}
}

// A timed allow goes before the file's rules: it wins over a deny there;
// Explain names it; at its end it counts no more.
func TestWithTimedOrder(t *testing.T) {
	rs, errs := Parse([]byte("deny name/https *.example.com:@https\nallow name/https ok.example.com:@https\n"), testSrcs)
	if errs != nil {
		t.Fatal(errs)
	}
	now := time.Unix(1e9, 0)
	q := Query{Proto: "tcp", Name: "a.example.com", Port: 443, Carries: WhatTLS}
	if e := rs.Explain(q, nil); e.Allowed || e.Rule == nil || e.Rule.Num != 1 {
		t.Fatalf("without timed: %+v", e)
	}
	ts := []TimedRule{
		{Until: now.Add(-time.Second), Text: "allow name/https gone.example.com:@https"}, // over
		{Until: now.Add(10 * time.Minute), Text: "allow name/https @nope:@https"},        // no such group: t1, left out
		{Until: now.Add(8 * time.Minute), Text: "allow name/https a.example.com:@https"}, // t2
		{Until: now.Add(9 * time.Minute), Text: "deny name/https b.example.com:@https"},  // no deny: t3, left out
	}
	wt, terrs := rs.WithTimed(ts, now)
	if len(terrs) != 2 || terrs[0].Ref != "t1" || terrs[1].Ref != "t3" {
		t.Fatalf("errors = %v", terrs)
	}
	if rs.Timed() != nil || len(rs.active()) != 2 {
		t.Fatal("WithTimed changed rs")
	}
	tr := wt.Timed()
	if len(tr) != 1 || tr[0].Ref() != "t2" || tr[0].Label() != "timed rule t2" || !tr[0].Until.Equal(now.Add(8*time.Minute)) {
		t.Fatalf("Timed = %+v", tr)
	}
	if wt.Len() != 2 || len(wt.List()) != 2 {
		t.Errorf("Len/List count the file's rules only: %d", wt.Len())
	}
	e := wt.Explain(q, nil)
	if !e.Allowed || e.Rule == nil || e.Rule.Timed != 2 || e.Rule.Label() != "timed rule t2" {
		t.Fatalf("with timed: %+v", e)
	}
	if !wt.Resolves("a.example.com") || rs.Resolves("a.example.com") {
		t.Error("the timed allow should make netd's DNS answer for its name")
	}
	if e := wt.Explain(Query{Proto: "tcp", Name: "ok.example.com", Port: 443, Carries: WhatTLS}, nil); e.Allowed || e.Rule.Num != 1 {
		t.Errorf("the file's order stays: %+v", e)
	}
	late, _ := rs.WithTimed(ts, now.Add(8*time.Minute))
	if e := late.Explain(q, nil); e.Allowed {
		t.Errorf("after its end: %+v", e)
	}
	if r := (Rule{Num: 3}); r.Label() != "rule 3" || r.Ref() != "3" {
		t.Errorf("file rule label %q", r.Label())
	}
}

// netd's TimedFile: a timed rule in the file opens a flow until its end
// by the (fake) clock, then not, with no command; the log says both.
func TestTimedFileExpiry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "p.timed")
	rs, errs := Parse([]byte("deny ip/tcp 0.0.0.0/0:22\n"), testSrcs)
	if errs != nil {
		t.Fatal(errs)
	}
	var logged []string
	tf := WatchTimed(path, func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) })
	now := time.Unix(1e9, 0)
	tf.SetClock(func() time.Time { return now })
	f := NewFilter(func() *Rules { return tf.Apply(rs) }, nil)
	f.host = &internet{addrs: func() ([]netip.Addr, error) { return nil, nil }}
	f.now = func() time.Time { return now }
	ap := netip.MustParseAddrPort("203.0.113.5:22")
	if _, err := f.Flow(ap, "tcp"); err == nil {
		t.Fatal("allowed with no timed rules")
	}
	if got := tf.Apply(rs); got.Timed() != nil {
		t.Fatal("timed rules without a file")
	}
	ts := []TimedRule{{Until: now.Add(time.Minute), Text: "allow ip/tcp 203.0.113.0/24:22"}}
	if err := os.WriteFile(path, FormatTimed(ts), 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(checkEvery) // looked at once a second at most
	if need, err := f.Flow(ap, "tcp"); err != nil || need != Pass {
		t.Fatalf("with the timed rule: %v %v", need, err)
	}
	a, b := tf.Apply(rs), tf.Apply(rs)
	if a != b {
		t.Error("Apply made new rules though nothing changed")
	}
	now = now.Add(58 * time.Second)
	if _, err := f.Flow(ap, "tcp"); err != nil {
		t.Fatalf("a second before its end: %v", err)
	}
	now = now.Add(time.Second)
	_, err := f.Flow(ap, "tcp")
	if err == nil || !strings.Contains(err.Error(), "rule 1: deny ip/tcp 0.0.0.0/0:22") {
		t.Fatalf("at its end: %v, want the file's deny", err)
	}
	if len(logged) != 2 || !strings.Contains(logged[0], "in force until") || !strings.Contains(logged[1], "ended") {
		t.Errorf("log = %q", logged)
	}
}

// Apply looks at the file at most once per checkEvery and reads it only
// when it changed: no stat or read per decision; the end goes by the
// clock in memory.
func TestTimedFileReadsOnChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.timed")
	now := time.Now()
	ts := []TimedRule{{Until: now.Add(time.Minute).Truncate(time.Second), Text: "allow ip/tcp 203.0.113.0/24:22"}}
	if err := os.WriteFile(path, FormatTimed(ts), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(path, old, old) // not too recent to tell
	stats, reads := 0, 0
	oldStat, oldRead := statFile, readFile
	statFile = func(p string) (os.FileInfo, error) { stats++; return os.Stat(p) }
	readFile = func(p string) ([]byte, error) { reads++; return os.ReadFile(p) }
	t.Cleanup(func() { statFile, readFile = oldStat, oldRead })
	tf := WatchTimed(path, nil)
	tf.SetClock(func() time.Time { return now })
	rs, _ := Parse(nil, testSrcs)
	for range 1000 {
		if len(tf.Apply(rs).Timed()) != 1 {
			t.Fatal("the timed rule is not in force")
		}
		now = now.Add(time.Millisecond) // a second in all
	}
	if stats != 1 || reads != 1 {
		t.Errorf("1000 decisions in a second: %d stats, %d reads; want 1, 1", stats, reads)
	}
	for range 5 {
		now = now.Add(checkEvery)
		tf.Apply(rs)
	}
	if stats != 6 || reads != 1 {
		t.Errorf("unchanged for 5 s: %d stats, %d reads; want 6, 1", stats, reads)
	}
	if err := os.WriteFile(path, FormatTimed(nil), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(tf.Apply(rs).Timed()) != 1 {
		t.Error("a change counted before the next look")
	}
	now = now.Add(checkEvery)
	if len(tf.Apply(rs).Timed()) != 0 || reads != 2 {
		t.Errorf("the change not read within a second: reads %d", reads)
	}
}
