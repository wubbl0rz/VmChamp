package netd

// The record of what network mode filtered refused (package blocks),
// and how the control socket serves it:
//
//	blocked          the record: "T <target>" and "E <event>" lines (JSON)
//	blocked follow   the same, then "live", then "E <event>" for each new
//	                 one and "C" when it is cleared, until the client goes
//	blocked clear    empties it
//	blocked ignore DURATION ADDR:PORT...   leaves tcp to those out for a
//	                 while: vmchamp's own tries (start's LAN check)

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
)

var errNoRecord = errors.New("no record of blocks: the machine is not in network mode filtered")

// recordDNS records a name filtered's DNS refused (na). No deny rule
// refuses one: DNS goes by the allow rules alone (Rules.Resolves).
func (n *Net) recordDNS(na egress.NameAnswer) {
	if n.cfg.Blocks == nil || na.Why == "not a name" {
		return
	}
	n.cfg.Blocks.Record(blocks.Event{Kind: "dns", Name: na.Name})
}

// recordFlow records a flow to dst by proto that the rules refused
// (err an *egress.Refusal; anything else no rule could change).
func (n *Net) recordFlow(proto string, dst netip.AddrPort, err error) {
	var r *egress.Refusal
	if n.cfg.Blocks == nil || !errors.As(err, &r) {
		return
	}
	e := blocks.Event{Kind: proto, Addr: dst.Addr().String(), Name: r.Name, Carries: map[string]string{egress.WhatTLS: "https", egress.WhatHTTP: "http"}[r.Carried], Rule: r.Rule, RuleText: r.RuleText}
	if proto != "icmp" {
		e.Port = int(dst.Port())
	}
	if n.hostAlias() && dst.Addr() == n.cfg.Network.HostAlias() {
		e.Addr = "host"
	}
	// Without a name it carried: the name its address was given out
	// for, where a rule for that name goes by the address (off 80 and
	// 443, udp, icmp).
	if e.Name == "" && len(r.Names) > 0 && (proto != "tcp" || e.Port != 80 && e.Port != 443) {
		e.Name = r.Names[0]
	}
	n.cfg.Blocks.Record(e)
}

// controlBlocked answers the blocked commands (arg after "blocked") on
// c; follow keeps c until the client closes it or ctx ends.
func (n *Net) controlBlocked(ctx context.Context, c net.Conn, arg string) error {
	rec := n.cfg.Blocks
	if rec == nil || n.filtering() == nil {
		return errNoRecord
	}
	switch sub, rest, _ := strings.Cut(arg, " "); sub {
	case "":
		s := rec.State()
		return writeState(c, &s)
	case "clear":
		return rec.Clear()
	case "ignore":
		f := strings.Fields(rest)
		if len(f) < 1 {
			return errors.New("blocked ignore DURATION ADDR:PORT...")
		}
		d, err := time.ParseDuration(f[0])
		if err != nil || d <= 0 || d > maxIgnore {
			return fmt.Errorf("blocked ignore %s: a duration up to %s", f[0], maxIgnore)
		}
		rec.Ignore(f[1:], d)
		return nil
	case "follow":
	default:
		return fmt.Errorf("blocked %s: blocked, blocked follow, blocked clear or blocked ignore", arg)
	}
	s, msgs, cancel := rec.Subscribe()
	defer cancel()
	bw := bufio.NewWriter(c)
	if err := writeState(bw, &s); err != nil {
		return err
	}
	fmt.Fprintln(bw, "live")
	if err := bw.Flush(); err != nil {
		return err
	}
	gone := make(chan struct{})
	go func() {
		io.Copy(io.Discard, c) // until the client closes
		close(gone)
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-gone:
			return nil
		case m, ok := <-msgs:
			if !ok {
				return nil
			}
			if m.Clear {
				fmt.Fprintln(bw, "C")
			} else if b, err := json.Marshal(m.Event); err == nil {
				fmt.Fprintf(bw, "E %s\n", b)
			}
			// More waiting: written together.
			if len(msgs) == 0 {
				c.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := bw.Flush(); err != nil {
					return nil
				}
			}
		}
	}
}

// writeState writes s as T and E lines.
func writeState(w io.Writer, s *blocks.State) error {
	bw := bufio.NewWriter(w)
	for _, t := range s.Targets {
		b, err := json.Marshal(t)
		if err != nil {
			return err
		}
		fmt.Fprintf(bw, "T %s\n", b)
	}
	for _, e := range s.Events {
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		fmt.Fprintf(bw, "E %s\n", b)
	}
	return bw.Flush()
}

// stateLine adds a T or E line to s; false: it is neither.
func stateLine(s *blocks.State, l string) (bool, error) {
	switch {
	case strings.HasPrefix(l, "T "):
		var t blocks.Target
		if err := json.Unmarshal([]byte(l[2:]), &t); err != nil {
			return true, err
		}
		t.Untrusted()
		s.Targets = append(s.Targets, t)
	case strings.HasPrefix(l, "E "):
		var e blocks.Event
		if err := json.Unmarshal([]byte(l[2:]), &e); err != nil {
			return true, err
		}
		e.Untrusted()
		s.Events = append(s.Events, e)
	default:
		return false, nil
	}
	return true, nil
}

// Blocked is the record of the netd with the control socket at path.
func Blocked(ctx context.Context, path string) (*blocks.State, error) {
	lines, err := Control(ctx, path, "blocked")
	if err != nil {
		return nil, err
	}
	s := &blocks.State{}
	for _, l := range lines {
		if _, err := stateLine(s, l); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// ClearBlocked empties the record of the netd at path.
func ClearBlocked(ctx context.Context, path string) error {
	_, err := Control(ctx, path, "blocked clear")
	return err
}

// maxIgnore bounds blocked ignore.
const maxIgnore = 5 * time.Minute

// IgnoreBlocked has the netd at path leave refused tcp flows to tries
// out of its record for d: vmchamp's own, as start's LAN check.
func IgnoreBlocked(ctx context.Context, path string, d time.Duration, tries []netip.AddrPort) error {
	cmd := "blocked ignore " + d.String()
	for _, t := range tries {
		cmd += " " + t.String()
	}
	_, err := Control(ctx, path, cmd)
	return err
}

// FollowBlocked is the record of the netd at path and its changes from
// then on, on the channel until ctx ends or that netd does (closed).
func FollowBlocked(ctx context.Context, path string) (*blocks.State, <-chan blocks.Msg, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, nil, err
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := fmt.Fprintln(c, "blocked follow"); err != nil {
		c.Close()
		return nil, nil, err
	}
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	s := &blocks.State{}
	for {
		if !sc.Scan() {
			c.Close()
			return nil, nil, cmpErr(sc.Err(), errors.New("netd: no answer"))
		}
		l := sc.Text()
		if l == "live" {
			break
		}
		if e, ok := strings.CutPrefix(l, "error: "); ok {
			c.Close()
			return nil, nil, errors.New(e)
		}
		if _, err := stateLine(s, l); err != nil {
			c.Close()
			return nil, nil, err
		}
	}
	c.SetDeadline(time.Time{})
	ch := make(chan blocks.Msg, 64)
	stop := context.AfterFunc(ctx, func() { c.Close() })
	go func() {
		defer close(ch)
		defer stop()
		defer c.Close()
		for sc.Scan() {
			l := sc.Text()
			var m blocks.Msg
			if l == "C" {
				m.Clear = true
			} else if e, ok := strings.CutPrefix(l, "E "); ok {
				var ev blocks.Event
				if json.Unmarshal([]byte(e), &ev) != nil {
					continue
				}
				m.Event = &ev
			} else {
				continue
			}
			select {
			case ch <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	return s, ch, nil
}

// cmpErr is err, else def.
func cmpErr(err, def error) error {
	if err != nil {
		return err
	}
	return def
}
