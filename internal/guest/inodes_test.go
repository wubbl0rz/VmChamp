package guest

import (
	"bytes"
	"context"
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
	if err := d.Run(ctx, &out); err != nil {
		t.Fatal(err)
	}
	if want := "inoded: keeps the cached files of the shares below 500 of 1000\ninoded: 600 files cached, 600 after dropping (drop 1, next at 700)\n"; out.String() != want {
		t.Errorf("log:\n%s", out.String())
	}
	// No count: it gives up.
	write(t, slabinfoFile, "slabinfo - version: 2.1\n")
	out.Reset()
	if err := d.Run(context.Background(), &out); err == nil || strings.Count(out.String(), "no fuse_inode") != 10 {
		t.Errorf("no count: %v\n%s", err, out.String())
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
