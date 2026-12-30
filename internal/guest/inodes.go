package guest

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Inoded is `vmchamp internal inoded`: it has the guest forget cached files
// of the virtiofs shares in time. virtiofsd keeps a file open on the host
// for each inode the guest has cached, up to Limit per share; past it every
// access to the share fails with ENFILE ("Too many open files in system").
// The guest frees inodes only under memory pressure, so a walk over a big
// tree (du, find) gets there with memory to spare.
//
// It counts the fuse inodes, of all shares together, and near the limit (see
// first) drops the unused dentries and inodes (drop_caches 2). A fuse inode
// goes with its last dentry, and its page cache with it: what the shares had
// cached is read from the host again. Inodes in use (open files, working
// directories, watches) stay.
type Inoded struct {
	Limit uint64
	// Rate is the most inodes a second a walk is taken to find: it says how
	// soon to count again, between MinWait and MaxWait.
	Rate             uint64
	MinWait, MaxWait time.Duration
}

// NewInoded is what the unit runs, for shares of limit open files each.
func NewInoded(limit uint64) Inoded {
	return Inoded{Limit: limit, Rate: 200_000, MinWait: 250 * time.Millisecond, MaxWait: 5 * time.Second}
}

// CmdlineShareFiles is plan.CmdlineShareFiles (plan's tests import this
// package).
const CmdlineShareFiles = "vmchamp.sharefiles"

// ShareFiles is the limit on the kernel command line, 0 if there is none.
func ShareFiles() uint64 {
	n, _ := strconv.ParseUint(parseCmdline(readString("/proc/cmdline"))[CmdlineShareFiles], 10, 64)
	return n
}

// The files Inoded reads and writes, under Root.
const (
	slabinfoFile   = "/proc/slabinfo"
	dropCachesFile = "/proc/sys/vm/drop_caches"
)

// first is the count to drop at when few inodes are in use: three quarters of
// the limit, as late as is safe, since a drop in a walk that would not have
// reached the limit only costs time. What is left must hold what a walk at
// Rate finds in half a second (a count that just missed it, MinWait, and as
// long again for the drop); a low limit has no room for that: half of it.
func (d Inoded) first() uint64 {
	return d.Limit - min(max(d.Limit/4, d.Rate/2), d.Limit/2)
}

// next is the count to drop at when n inodes are cached and cannot go:
// first, or above that a quarter of the way from n to the limit, so inodes
// in use do not cause a drop at every count.
func (d Inoded) next(n uint64) uint64 {
	step := d.Limit / 64
	if n < d.Limit {
		step = max(step, (d.Limit-n)/4)
	}
	return max(d.first(), n+step, 1)
}

// wait is how long n inodes take at least to grow to at.
func (d Inoded) wait(n, at uint64) time.Duration {
	if n >= at {
		return d.MinWait
	}
	w := time.Duration(float64(at-n) / float64(d.Rate) * float64(time.Second))
	return min(max(w, d.MinWait), d.MaxWait)
}

// inodeRound is what a round did: before inodes were cached, and if it
// dropped, after are left.
type inodeRound struct {
	before, after uint64
	dropped       bool
	wait          time.Duration
}

// round counts, and drops from *at on, which it moves.
func (d Inoded) round(at *uint64) (inodeRound, error) {
	n, err := fuseInodes()
	if err != nil {
		return inodeRound{wait: d.MaxWait}, err
	}
	r := inodeRound{before: n, after: n}
	if n >= *at {
		if err := os.WriteFile(path(dropCachesFile), []byte("2"), 0); err != nil {
			return inodeRound{wait: d.MaxWait}, err
		}
		r.dropped = true
		if r.after, err = fuseInodes(); err != nil {
			return inodeRound{wait: d.MaxWait}, err
		}
		*at = d.next(r.after)
	} else {
		*at = min(*at, d.next(n))
	}
	r.wait = d.wait(r.after, *at)
	return r, nil
}

// Run runs rounds until ctx ends, logging the first drop and then, every
// logEvery at most, how many there were. Where it cannot count (a kernel
// without slabinfo) or 10 rounds in a row fail, it says so once and ends
// without an error: a restart would not help.
func (d Inoded) Run(ctx context.Context, out io.Writer) {
	const logEvery = time.Minute
	if _, err := fuseInodes(); err != nil {
		fmt.Fprintf(out, "inoded: cannot count the cached files of the shares, ends: %v\n", err)
		return
	}
	fmt.Fprintf(out, "inoded: keeps the cached files of the shares below %d of %d\n", d.first(), d.Limit)
	at := d.next(0)
	fails, drops := 0, 0
	var lastLog time.Time
	for {
		r, err := d.round(&at)
		if err != nil {
			if fails++; fails >= 10 {
				fmt.Fprintf(out, "inoded: %d rounds failed, ends: %v\n", fails, err)
				return
			}
		} else {
			fails = 0
		}
		if r.dropped {
			drops++
			if time.Since(lastLog) >= logEvery {
				fmt.Fprintf(out, "inoded: %d files cached, %d after dropping (drop %d, next at %d)\n", r.before, r.after, drops, at)
				lastLog = time.Now()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(r.wait):
		}
	}
}

// fuseInodes is the number of fuse inodes in memory, from the slab
// allocator: of all fuse mounts, a few freed ones among them.
func fuseInodes() (uint64, error) {
	b, err := os.ReadFile(path(slabinfoFile))
	if err != nil {
		return 0, err
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) > 1 && f[0] == "fuse_inode" {
			return strconv.ParseUint(f[1], 10, 64)
		}
	}
	return 0, fmt.Errorf("%s: no fuse_inode", slabinfoFile)
}
