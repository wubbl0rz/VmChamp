package main

// The live part of vmchamp filter groups show for a name group: the
// addresses the running netd's DNS handed out lately for the group's
// names (netd's control command names), by include; a wildcard's the
// names asked for under it. Read only.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Compact show: at most this many addresses per name and names per
// wildcard (--verbose: all).
const showAddrs, showNames = 3, 5

// errNoNetd: no machine of the project runs.
var errNoNetd = errors.New("no machine runs")

// netdNames are the addresses the DNS of the netd of p's running
// machine handed out lately (netd.QueryNames); errNoNetd if none runs.
// A var for tests.
var netdNames = func(ctx context.Context, p *project.Project) ([]netd.NameAddr, int, error) {
	ctl := netdControl(ctx, p)
	if ctl == "" {
		return nil, 0, errNoNetd
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return netd.QueryNames(ctx, ctl)
}

// liveAddr is an address handed out for a name.
type liveAddr struct {
	Addr      netip.Addr `json:"address"`
	Answered  time.Time  `json:"answered"`
	OpenUntil time.Time  `json:"open_until"`
}

// liveName is a name of a group with its addresses, the most recently
// answered first.
type liveName struct {
	Name  string     `json:"name"`
	Entry string     `json:"entry"` // the include that takes it
	Addrs []liveAddr `json:"addresses"`
}

// groupLive is what the running netd knows of a name group's names.
type groupLive struct {
	Running bool   `json:"running"`         // a machine of the project runs
	Error   string `json:"error,omitempty"` // its netd did not tell (not in filtered, ...): no names
	// HoldFor: an address stays open for its name this long after the
	// last answer that had it; names asked for longer ago are gone.
	HoldFor  int        `json:"hold_for_seconds"`
	Names    []liveName `json:"names"`
	NotAsked []string   `json:"not_asked"` // includes (not wildcards) without an answer lately
	More     int        `json:"more,omitempty"`
}

// groupLiveOf is what the netd of p's machine knows of the name group g
// of rs.
func groupLiveOf(ctx context.Context, p *project.Project, rs *egress.Rules, g egress.Group) *groupLive {
	as, more, err := netdNames(ctx, p)
	switch {
	case errors.Is(err, errNoNetd):
		l := liveNames(rs, g, nil, 0)
		l.Running, l.NotAsked = false, []string{}
		return l
	case err != nil:
		l := liveNames(rs, g, nil, 0)
		l.Error, l.NotAsked = err.Error(), []string{}
		return l
	}
	return liveNames(rs, g, as, more)
}

// liveNames are the names of as the group g of rs takes (not those it
// excludes), by include in g's order, then by name.
func liveNames(rs *egress.Rules, g egress.Group, as []netd.NameAddr, more int) *groupLive {
	l := &groupLive{Running: true, HoldFor: int(egress.HoldFor / time.Second), Names: []liveName{}, NotAsked: []string{}, More: more}
	by := map[string]*liveName{}
	for _, a := range as {
		ln := by[a.Name]
		if ln == nil {
			ok, entry, _ := rs.GroupMatch(g.Name, a.Name)
			if !ok {
				continue
			}
			ln = &liveName{Name: a.Name, Entry: entry}
			by[a.Name] = ln
		}
		ln.Addrs = append(ln.Addrs, liveAddr{Addr: a.Addr, Answered: a.Answered, OpenUntil: a.Until})
	}
	for _, ln := range by {
		slices.SortStableFunc(ln.Addrs, func(a, b liveAddr) int {
			if c := b.Answered.Compare(a.Answered); c != 0 {
				return c
			}
			return a.Addr.Compare(b.Addr)
		})
		l.Names = append(l.Names, *ln)
	}
	slices.SortFunc(l.Names, func(a, b liveName) int {
		if c := slices.Index(g.Include, a.Entry) - slices.Index(g.Include, b.Entry); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	for _, e := range g.Include {
		if !strings.HasPrefix(e, "*") && by[e] == nil {
			l.NotAsked = append(l.NotAsked, e)
		}
	}
	return l
}

// writeGroupLive writes l, the live part of filter groups show for the
// name group of p (users: the rules that use it), as of now.
func writeGroupLive(w io.Writer, p *project.Project, l *groupLive, users []egress.Rule, now time.Time, verbose bool) {
	switch {
	case !l.Running:
		fmt.Fprintf(w, "  %s\n", ui.Dim("no machine of "+p.Name+" runs: no live addresses (netd learns them from the DNS answers it gives in network mode filtered)"))
		return
	case l.Error != "":
		fmt.Fprintf(w, "  %s\n", ui.Dim("live addresses: the netd of "+p.Name+"'s machine does not tell: "+l.Error))
		return
	}
	hold := durText(time.Duration(l.HoldFor) * time.Second)
	fmt.Fprintf(w, "  live, from the running netd of %s: the addresses its DNS gave for these names in the last %s (IPv4 only)\n", p.Name, hold)
	if len(l.Names) == 0 {
		fmt.Fprintf(w, "    %s\n", ui.Dim("none: no name of the group was asked for lately"))
	}
	var rows [][2]string // name column, the rest
	entry := ""
	shown := 0
	for i, ln := range l.Names {
		wild := strings.HasPrefix(ln.Entry, "*")
		if wild && ln.Entry != entry {
			n := 0
			for _, o := range l.Names[i:] {
				if o.Entry == ln.Entry {
					n++
				}
			}
			rows = append(rows, [2]string{ln.Entry, fmt.Sprintf("%d %s asked for", n, plural(n, "name"))})
			shown = 0
		}
		entry = ln.Entry
		if wild {
			shown++
			if shown > showNames && !verbose {
				if shown == showNames+1 {
					n := 0
					for _, o := range l.Names[i:] {
						if o.Entry == ln.Entry {
							n++
						}
					}
					rows = append(rows, [2]string{"  …", ui.Dim(fmt.Sprintf("+%d more %s (--verbose)", n, plural(n, "name")))})
				}
				continue
			}
		}
		name := ln.Name
		if wild {
			name = "  " + name
		}
		if verbose {
			for j, a := range ln.Addrs {
				n := name
				if j > 0 {
					n = ""
				}
				rows = append(rows, [2]string{n, fmt.Sprintf("%-15s  %s", a.Addr, ui.Dim(fmt.Sprintf("answered %s, open until %s", ui.AgoAt(a.Answered, now), a.OpenUntil.Local().Format("15:04:05"))))})
			}
			continue
		}
		var addrs []string
		for _, a := range ln.Addrs[:min(len(ln.Addrs), showAddrs)] {
			addrs = append(addrs, a.Addr.String())
		}
		s := strings.Join(addrs, ", ")
		if k := len(ln.Addrs) - showAddrs; k > 0 {
			s += fmt.Sprintf(" +%d more", k)
		}
		rows = append(rows, [2]string{name, s + "  " + ui.Dim(ui.AgoAt(ln.Addrs[0].Answered, now))})
	}
	width := 0
	for _, r := range rows {
		width = max(width, len([]rune(r[0])))
	}
	for _, r := range rows {
		line := "    " + r[0] + strings.Repeat(" ", width-len([]rune(r[0]))) + "  " + r[1]
		if ui.Interactive() && !verbose {
			line = ui.Cut(line, ui.Width())
		}
		fmt.Fprintln(w, strings.TrimRight(line, " "))
	}
	if len(l.NotAsked) > 0 {
		fmt.Fprintf(w, "    %s\n", ui.Dim("not asked for lately: "+strings.Join(l.NotAsked, ", ")))
	}
	if l.More > 0 {
		fmt.Fprintf(w, "    %s\n", ui.Dim(fmt.Sprintf("netd left out %d more addresses of other names", l.More)))
	}
	var ip, name []string
	for _, r := range users {
		if r.Kind == egress.KindIP {
			ip = append(ip, fmt.Sprintf("rule %d", r.Num))
		} else {
			name = append(name, fmt.Sprintf("rule %d", r.Num))
		}
	}
	if len(ip) > 0 {
		fmt.Fprintf(w, "    %s\n", ui.Dim(strings.Join(ip, ", ")+" (ip/): by these addresses"))
	}
	if len(name) > 0 {
		fmt.Fprintf(w, "    %s\n", ui.Dim(strings.Join(name, ", ")+" (name/): by the name a flow carries (TLS server name, HTTP Host), on an address handed out for a name"))
	}
}
