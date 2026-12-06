package netd

// The control command names: the addresses filtered's DNS handed out
// lately, by name (egress.Filter.Held), for vmchamp filter groups show.
// Read only; at most maxNames lines.

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// maxNames is the most lines the control command names answers with
// (egress keeps at most 8192 pairs anyway); more: a last line "more N".
const maxNames = 8192

// NameAddr is an address netd's DNS handed out for a name: when it last
// did, and until when the address stays open for the name's rules.
type NameAddr struct {
	Name     string
	Addr     netip.Addr
	Answered time.Time
	Until    time.Time
}

// nameLine is h as a line of the control command names: "NAME ADDR
// ANSWERED UNTIL", the times in Unix nanoseconds.
func nameLine(h egress.HeldAddr) string {
	return fmt.Sprintf("%s %s %d %d", h.Name, h.Addr, h.Answered.UnixNano(), h.Until.UnixNano())
}

// controlNames answers the control command names: an error out of
// network mode filtered.
func (n *Net) controlNames() ([]string, error) {
	f := n.filtering()
	if f == nil {
		return nil, fmt.Errorf("not in network mode filtered (in %s)", n.Mode())
	}
	held := f.Held()
	var out []string
	for i, h := range held {
		if i == maxNames {
			out = append(out, fmt.Sprintf("more %d", len(held)-maxNames))
			break
		}
		out = append(out, nameLine(h))
	}
	return out, nil
}

// QueryNames asks the netd of the control socket ctl for the addresses
// its DNS handed out lately (control command names), by name, the most
// recently answered first; more: how many it left out.
func QueryNames(ctx context.Context, ctl string) (as []NameAddr, more int, err error) {
	lines, err := Control(ctx, ctl, "names")
	if err != nil {
		return nil, 0, err
	}
	for _, l := range lines[:min(len(lines), maxNames+1)] {
		f := strings.Fields(l)
		if len(f) == 2 && f[0] == "more" {
			if more, err = strconv.Atoi(f[1]); err != nil {
				return nil, 0, fmt.Errorf("netd: names answered %q", l)
			}
			continue
		}
		if len(f) != 4 {
			return nil, 0, fmt.Errorf("netd: names answered %q", l)
		}
		a, err := netip.ParseAddr(f[1])
		t1, err1 := strconv.ParseInt(f[2], 10, 64)
		t2, err2 := strconv.ParseInt(f[3], 10, 64)
		if err != nil || err1 != nil || err2 != nil {
			return nil, 0, fmt.Errorf("netd: names answered %q", l)
		}
		as = append(as, NameAddr{Name: f[0], Addr: a, Answered: time.Unix(0, t1), Until: time.Unix(0, t2)})
	}
	return as, more, nil
}
