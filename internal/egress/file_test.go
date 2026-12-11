package egress

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// logs collects log lines.
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) printf(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, a...))
}

func (l *logs) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.lines
	l.lines = nil
	return s
}

func TestFile(t *testing.T) {
	old := checkEvery
	checkEvery = 0
	defer func() { checkEvery = old }()
	path := filepath.Join(t.TempDir(), "allow")
	var lg logs
	get := File(path, nil, lg.printf)

	if l := get(); l.Len() != 0 {
		t.Fatalf("missing file: %d rules", l.Len())
	}
	if s := lg.take(); len(s) != 1 || !strings.Contains(s[0], "nothing is allowed") {
		t.Errorf("missing file logs %q", s)
	}
	get()
	if s := lg.take(); len(s) != 0 {
		t.Errorf("logs again without a change: %q", s)
	}

	// Errors and no good version before: nothing is allowed.
	os.WriteFile(path, []byte("allow name/https github.com:443\nallow bad host\n"), 0o600)
	l := get()
	if l.Len() != 0 {
		t.Fatalf("a first file with errors: %d rules", l.Len())
	}
	if s := lg.take(); len(s) != 2 || !strings.Contains(s[0], "line 2") || !strings.Contains(s[1], "nothing is allowed until it is fixed") {
		t.Errorf("logs %q", s)
	}
	if get() != l {
		t.Error("reparsed an unchanged file")
	}
	if st := WatchRules(path, nil, nil).State(); len(st.Errors) != 1 || !st.Good.IsZero() {
		t.Errorf("state %+v", st)
	}

	os.WriteFile(path, []byte("allow name/https github.com:443\nallow name/https gitlab.com:443\n"), 0o600)
	if l = get(); !has(l, "gitlab.com") {
		t.Fatal("change not picked up")
	}
	if s := lg.take(); len(s) != 1 || !strings.HasSuffix(s[0], ": 2 rules") {
		t.Errorf("logs %q", s)
	}

	// Unreadable: the last good list stays, logged once.
	os.Chmod(path, 0)
	if f, err := os.Open(path); err == nil {
		f.Close()
		t.Skip("running as root: chmod does not stop reading")
	}
	os.Chtimes(path, time.Now(), time.Now().Add(time.Hour))
	if got := get(); got != l {
		t.Error("read error dropped the list")
	}
	get()
	if s := lg.take(); len(s) != 1 || !strings.Contains(s[0], "keeping") {
		t.Errorf("read error logs %q", s)
	}
	os.Chmod(path, 0o600)
	if got := get(); got == l || !has(got, "gitlab.com") {
		t.Error("not read again once readable")
	}

	os.Remove(path)
	if get().Len() != 0 {
		t.Error("removed file keeps its list")
	}
}

// A file with an error in any line is not gone by: the last good
// version stays in force, a broken deny never opens what it was to
// close; fixed, it counts at once.
func TestFileKeepsLastGood(t *testing.T) {
	old := checkEvery
	checkEvery = 0
	defer func() { checkEvery = old }()
	path := filepath.Join(t.TempDir(), "rules")
	good := "deny name/https evil.example.com:@https\nallow name/https *:@https\n"
	os.WriteFile(path, []byte(good), 0o600)
	before := time.Now().Add(-time.Hour)
	os.Chtimes(path, before, before)
	var lg logs
	rf := WatchRules(path, []GroupSource{Shipped(nil, "")}, lg.printf)
	f := NewFilter(rf.Rules, nil)
	evil := Query{Proto: "tcp", Name: "evil.example.com", Port: 443, Carries: WhatTLS}
	if e := rf.Rules().Explain(evil, nil); e.Allowed {
		t.Fatal("evil allowed by the good rules")
	}
	// A typo in the deny: skipped alone, the allow below would take evil.
	os.WriteFile(path, []byte("deny name/https evil.example.com:@htps\nallow name/https *:@https\n"), 0o600)
	rs := rf.Rules()
	if e := rs.Explain(evil, nil); e.Allowed || e.Rule == nil || e.Rule.Text != "deny name/https evil.example.com:@https" {
		t.Errorf("a broken deny: %+v", e)
	}
	if f.Name("evil.example.com").Allowed != true {
		t.Error("the last good rules resolve every name")
	}
	st := rf.State()
	if len(st.Errors) != 1 || !strings.Contains(st.Errors[0].Error(), "line 1") || !st.Good.Equal(before) {
		t.Errorf("state %+v, want the good version of %s", st, before)
	}
	if s := strings.Join(lg.take(), "\n"); !strings.Contains(s, "@htps") || !strings.Contains(s, "keeping the last good version") {
		t.Errorf("logs %q", s)
	}
	// A rule with an unknown group is an error too.
	os.WriteFile(path, []byte("allow name/https @nope:@https\n"), 0o600)
	if rs := rf.Rules(); rs.Len() != 2 {
		t.Errorf("unknown group: %d rules in force", rs.Len())
	}
	// Fixed: counts at once.
	os.WriteFile(path, []byte("allow name/https evil.example.com:@https\n"), 0o600)
	if e := rf.Rules().Explain(evil, nil); !e.Allowed {
		t.Error("the fixed file does not count")
	}
	if st := rf.State(); len(st.Errors) != 0 || st.Good.Equal(before) {
		t.Errorf("state after the fix %+v", st)
	}
}

// An edit counts from the very next call, without waiting for
// checkEvery; a file that looks unchanged is read once per checkEvery.
func TestFileSeesEditAtOnce(t *testing.T) {
	old, oldRead := checkEvery, readFile
	checkEvery = time.Hour
	reads := 0
	readFile = func(p string) ([]byte, error) { reads++; return os.ReadFile(p) }
	defer func() { checkEvery, readFile = old, oldRead }()
	path := filepath.Join(t.TempDir(), "allow")
	get := File(path, nil, nil)
	if get().Len() != 0 {
		t.Fatal("no file")
	}
	os.WriteFile(path, []byte("allow name/https github.com:443\n"), 0o600)
	if !has(get(), "github.com") {
		t.Fatal("new file not seen at once")
	}
	os.WriteFile(path, []byte("allow name/https github.com:443\nallow name/https gitlab.com:443\n"), 0o600)
	if !has(get(), "gitlab.com") {
		t.Fatal("edit not seen at once")
	}
	// Old enough an mtime, the same stamp: no more reads.
	past := time.Now().Add(-2 * time.Hour)
	os.Chtimes(path, past, past)
	get()
	reads = 0
	for range 10 {
		get()
	}
	if reads != 0 {
		t.Errorf("an unchanged file read %d times within checkEvery", reads)
	}
	// An edit keeping the size: its mtime is new.
	os.WriteFile(path, []byte("allow name/https github.com:443\nallow name/https gitlab.org:443\n"), 0o600)
	if l := get(); !has(l, "gitlab.org") || has(l, "gitlab.com") {
		t.Error("same-size edit not seen at once")
	}
}

// Requests and reloads at the same time (go test -race): each request
// gets a whole list, one version of the file, and keeps it unchanged
// while reloads swap in newer ones; the last edit counts from the next
// request on.
func TestFileConcurrent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "allow")
	// Replaced as editors do (a new file renamed over it): never half.
	write := func(s string) {
		tmp := filepath.Join(dir, "tmp")
		if err := os.WriteFile(tmp, []byte(s), 0o600); err != nil {
			t.Error(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Error(err)
		}
	}
	a, b := netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("203.0.113.2")
	write("allow ip/tcp 203.0.113.1/32:1-65535\n")
	get := File(path, nil, nil)
	p := NewFilter(get, nil)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				l := get()
				first := hasNet(l, a)
				if first == hasNet(l, b) {
					t.Error("not one whole version of the file")
					return
				}
				p.VetAddr(netip.AddrPortFrom(a, 443), "tcp")
				// A request in flight keeps its rules across reloads.
				time.Sleep(time.Millisecond)
				if hasNet(l, a) != first {
					t.Error("the rules changed under a request")
					return
				}
			}
		})
	}
	for i := range 200 {
		if i%2 == 0 {
			write("allow ip/tcp 203.0.113.2/32:1-65535\n")
		} else {
			write("allow ip/tcp 203.0.113.1/32:1-65535\n")
		}
	}
	close(stop)
	wg.Wait()
	write("allow ip/tcp 203.0.113.2/32:1-65535\nallow ip/tcp 203.0.113.3/32:1-65535\n")
	if err := p.VetAddr(netip.MustParseAddrPort("203.0.113.3:443"), "tcp"); err != nil {
		t.Errorf("last edit, next request: %v", err)
	}
}

func TestFileSameSizeAndMtime(t *testing.T) {
	old := checkEvery
	checkEvery = 0
	defer func() { checkEvery = old }()
	path := filepath.Join(t.TempDir(), "allow")
	os.WriteFile(path, []byte("allow name/https github.com:443\n"), 0o600)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	get := File(path, nil, nil)
	if !has(get(), "github.com") {
		t.Fatal("first read")
	}
	os.WriteFile(path, []byte("allow name/https gitlab.com:443\n"), 0o600)
	if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if fi2, _ := os.Stat(path); fi2.Size() != fi.Size() || !fi2.ModTime().Equal(fi.ModTime()) {
		t.Fatal("size or mtime changed")
	}
	if l := get(); !has(l, "gitlab.com") || has(l, "github.com") {
		t.Error("content change with the same size and mtime not picked up")
	}
}

// has tells whether rs has a rule for name.
func has(rs *Rules, name string) bool {
	for _, r := range rs.all() {
		if r.tgt.pat.name == name {
			return true
		}
	}
	return false
}

// hasNet tells whether rs has a rule for a network with a.
func hasNet(rs *Rules, a netip.Addr) bool {
	for _, r := range rs.all() {
		if r.tgt.net.IsValid() && r.tgt.net.Contains(a) {
			return true
		}
	}
	return false
}
