package fork

import (
	"bufio"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// asBuffered is r as a *bufio.Reader, itself if it is one: what was read
// ahead stays for the next reader.
func asBuffered(r io.Reader) *bufio.Reader {
	if br, ok := r.(*bufio.Reader); ok {
		return br
	}
	return bufio.NewReader(r)
}

// UsedGroups are the names (with @) of the groups the rules use, in the
// order they first appear, as text: no parse, so a rules file that does
// not read on this vmchamp still names its groups.
func UsedGroups(rules string) []string {
	var names []string
	for l := range strings.Lines(strings.ToLower(rules)) {
		l, _, _ = strings.Cut(l, "#")
		f := strings.Fields(l)
		if len(f) < 3 || f[0] != "allow" && f[0] != "deny" {
			continue
		}
		a, b, _ := strings.Cut(f[2], ":")
		for _, n := range []string{a, b} {
			if strings.HasPrefix(n, "@") && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	return names
}

// GlobalBlocks are the groups of the global groups file (its content)
// that names lists, as blocks (egress.FormatGroups): what the source
// sends. Names the file has not (vmchamp's own groups, a feature's) are
// left out.
func GlobalBlocks(file string, names []string) (string, error) {
	gs, errs := egress.ParseGroups([]byte(file), egress.OriginGlobal)
	var out []egress.Group
	for _, g := range gs {
		if slices.Contains(names, g.Name) {
			if g.Broken != "" {
				return "", fmt.Errorf("the global group %s has an error (%s): vmchamp filter groups show %s", g.Name, g.Broken, g.Name)
			}
			out = append(out, g)
		}
	}
	_ = errs // a broken group nobody sends is the user's business here
	return egress.FormatGroups(out), nil
}

// GroupPlan is what the target does with the groups sent.
type GroupPlan struct {
	Add   []egress.Group // not there: appended to the target's file
	Same  []string       // there, the same
	Clash []string       // there, different
}

// PlanGroups compares the groups sent (blocks) with the target's global
// groups file (its content).
func PlanGroups(sent, target string) (GroupPlan, error) {
	var p GroupPlan
	in, errs := egress.ParseGroups([]byte(sent), egress.OriginGlobal)
	if len(errs) > 0 {
		return p, fmt.Errorf("the groups sent do not read on this host: %v", errs[0])
	}
	have, _ := egress.ParseGroups([]byte(target), egress.OriginGlobal)
	for _, g := range in {
		i := slices.IndexFunc(have, func(h egress.Group) bool { return h.Name == g.Name })
		switch {
		case i < 0:
			p.Add = append(p.Add, g)
		case sameGroup(have[i], g):
			p.Same = append(p.Same, g.Name)
		default:
			p.Clash = append(p.Clash, g.Name)
		}
	}
	return p, nil
}

// sameGroup tells whether a and b hold the same entries (in any order).
func sameGroup(a, b egress.Group) bool {
	eq := func(x, y []string) bool {
		x, y = slices.Clone(x), slices.Clone(y)
		slices.Sort(x)
		slices.Sort(y)
		return slices.Equal(x, y)
	}
	return eq(a.Include, b.Include) && eq(a.Exclude, b.Exclude)
}

// AppendGroups is the target's groups file with gs added at its end,
// under a comment that says where they came from: from, a host's name as
// the other side gave it (hostWord), and how (fork, import).
func AppendGroups(target string, gs []egress.Group, from, how string) string {
	if len(gs) == 0 {
		return target
	}
	var b strings.Builder
	b.WriteString(target)
	if target != "" && !strings.HasSuffix(target, "\n") {
		b.WriteString("\n")
	}
	if target != "" {
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "# from %s (vmchamp %s)\n", hostWord(from), how)
	b.WriteString(egress.FormatGroups(gs))
	return b.String()
}

// hostWord is s as one word of a comment: a newline in it would write
// groups of its own into the file.
func hostWord(s string) string {
	s = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' {
			return r
		}
		return -1
	}, s)
	return cmpOr(s[:min(len(s), 64)], "another host")
}

// FeaturePlan is what the target does with the user's own features
// sent: names to add, the same there, different there.
type FeaturePlan struct {
	Add         map[string]string
	Same, Clash []string
}

// PlanFeatures compares the features sent with the target's (have:
// name → file content, "" if none).
func PlanFeatures(sent map[string]string, have func(name string) (string, bool)) FeaturePlan {
	p := FeaturePlan{Add: map[string]string{}}
	for _, n := range sortedKeys(sent) {
		cur, ok := have(n)
		switch {
		case !ok:
			p.Add[n] = sent[n]
		case cur == sent[n]:
			p.Same = append(p.Same, n)
		default:
			p.Clash = append(p.Clash, n)
		}
	}
	return p
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}
