package guest

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// fakeInodes makes /proc/slabinfo say n fuse inodes.
func fakeInodes(t *testing.T, n int) {
	t.Helper()
	write(t, slabinfoFile, "slabinfo - version: 2.1\n# name <active_objs> <num_objs>\nfuse_request 1 2 3\n"+
		"fuse_inode "+itoa(n)+" 999999 896 18 4 : tunables 0 0 0 : slabdata 11 11 0\ndentry 5 6 7\n")
}

func TestInodedRound(t *testing.T) {
	fakeRoot(t, nil)
	d := NewInoded(1000)
	at := d.next(0)
	if at != 500 {
		t.Fatalf("first drop at %d", at)
	}
	round := func(n int, dropped bool, wantAt uint64) {
		t.Helper()
		fakeInodes(t, n)
		write(t, dropCachesFile, "")
		r, err := d.round(&at)
		if err != nil || r.dropped != dropped || at != wantAt || (read(t, dropCachesFile) == "2") != dropped {
			t.Errorf("%d inodes: %+v %v, next at %d, want %d; wrote %q", n, r, err, at, wantAt, read(t, dropCachesFile))
		}
	}
	round(499, false, 500)
	// The fake's drop frees nothing: all 500 are in use, so the next is
	// later, but always before the limit.
	round(500, true, 625)
	round(600, false, 625)
	round(700, true, 775)
	round(990, true, 1005)
	// Several shares together may have more than one's limit.
	round(1500, true, 1515)
	// They are let go: back to half the limit.
	round(100, false, 500)
}

// It counts again before the fastest walk can get from there to the limit.
func TestInodedWait(t *testing.T) {
	d := NewInoded(1_000_000)
	for _, c := range []struct {
		n    uint64
		want time.Duration
	}{{0, 2500 * time.Millisecond}, {400_000, 500 * time.Millisecond}, {499_999, d.MinWait}, {600_000, d.MinWait}} {
		if got := d.wait(c.n, 500_000); got != c.want {
			t.Errorf("%d inodes: %s, want %s", c.n, got, c.want)
		}
	}
	if got := d.wait(0, 1<<40); got != d.MaxWait {
		t.Errorf("far from the limit: %s", got)
	}
}

func TestInodedRun(t *testing.T) {
	fakeRoot(t, nil)
	write(t, dropCachesFile, "")
	fakeInodes(t, 600)
	d := NewInoded(1000)
	d.MinWait, d.MaxWait = time.Millisecond, time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	d.Run(ctx, &out)
	if want := "inoded: keeps the cached files of the shares below 500 of 1000\ninoded: 600 files cached, 600 after dropping (drop 1, next at 700)\n"; out.String() != want {
		t.Errorf("log:\n%s", out.String())
	}
}

// A kernel that does not count fuse inodes, or no slabinfo at all: one
// line, and it ends without an error, so systemd does not start it again.
func TestInodedCannotCount(t *testing.T) {
	fakeRoot(t, nil)
	run := func() string {
		var out bytes.Buffer
		NewInoded(1000).Run(context.Background(), &out)
		return out.String()
	}
	for _, slabinfo := range []string{"", "slabinfo - version: 2.1\n"} {
		if slabinfo != "" {
			write(t, slabinfoFile, slabinfo)
		}
		if got := run(); !strings.HasPrefix(got, "inoded: cannot count") || strings.Count(got, "\n") != 1 {
			t.Errorf("slabinfo %q:\n%s", slabinfo, got)
		}
	}
}

// It cannot drop (no such file here): it ends after 10 rounds, said once.
func TestInodedCannotDrop(t *testing.T) {
	fakeRoot(t, nil)
	fakeInodes(t, 600)
	d := NewInoded(1000)
	d.MaxWait = time.Millisecond
	if err := os.MkdirAll(path(dropCachesFile), 0o755); err != nil { // a dir: no write
		t.Fatal(err)
	}
	var out bytes.Buffer
	d.Run(context.Background(), &out)
	if got := out.String(); strings.Count(got, "\n") != 2 || !strings.Contains(got, "10 rounds failed, ends") {
		t.Errorf("log:\n%s", got)
	}
}

// With many inodes in use a walk causes a drop only each time it has
// found a quarter of what is left; without a walk there is none.
func TestInodedInUse(t *testing.T) {
	d := NewInoded(1_000_000)
	const inUse = 700_000
	at, n, drops := d.next(0), uint64(inUse), 0
	for range 100 { // the count stands still
		if n >= at {
			drops++
			at = d.next(n)
		}
	}
	if drops != 1 || at != 775_000 {
		t.Errorf("standing still: %d drops, next at %d", drops, at)
	}
	drops = 0
	for range 1000 { // a walk over 1,000,000 files
		if n += 1000; n >= at {
			drops++
			n = inUse
			at = d.next(n)
		}
	}
	if drops != 13 {
		t.Errorf("a walk: %d drops", drops)
	}
}

func TestShareFiles(t *testing.T) {
	fakeRoot(t, map[string]string{"/proc/cmdline": "root=/dev/vda rw vmchamp.net=closed vmchamp.sharefiles=524288\n"})
	if n := ShareFiles(); n != 524288 {
		t.Error(n)
	}
	write(t, "/proc/cmdline", "root=/dev/vda rw vmchamp.net=closed\n")
	if n := ShareFiles(); n != 0 {
		t.Error(n)
	}
}
