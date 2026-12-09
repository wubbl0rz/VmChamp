package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// replaceReasons says in a few words why m no longer is what the project
// asks for and needs a new machine, nothing if it does not; and what of
// it a stopped machine takes without a new one (rs). Another hash
// (plan.MachineHash: setup's Linux, the host's timezone or
// locale, plan.MachineRev) or fresh (the image start just built, or
// the newer base start was told to rebuild it on; "" if none), a
// smaller disk or another setting the backend cannot change in place
// (engine.Resizable) mean a new machine. CPUs, memory, a larger disk,
// the network mode, and on vm nested, do not: the backend's Resize
// changes them. The ssh key and git identity do not either: start gives
// every machine the current ones (plan.Setup). Nor does a new vmchamp
// whose base differs, as long as plan.MachineRev stays. Another user
// name (user, vmchamp's config; userLabel) says so: the hash has it too.
func replaceReasons(m *engine.Machine, s *settings.Settings, user, hash, fresh string) (why []string, rs resize) {
	if m.Backend != s.Backend {
		// Another backend makes it anew: what it says beside does not matter.
		return []string{"backend changed to " + s.Backend}, resize{}
	}
	if c := m.Caps(); c.RevLabel != "" && m.Labels[c.RevLabel] != c.Rev {
		// The backend's of an older vmchamp (Docker's keeps CAP_SYS_ADMIN).
		why = append(why, c.Noun+" of an older vmchamp")
	}
	userChanged := m.Labels[userLabel] != "" && m.Labels[userLabel] != user
	if userChanged {
		why = append(why, "user name "+m.Labels[userLabel]+" → "+user)
	}
	if m.Labels[plan.HashLabel] != hash {
		if !userChanged {
			why = append(why, "a feature's manifest or the base changed")
		}
	} else if fresh != "" && m.Labels[imageLabel] != fresh {
		why = append(why, "newer image")
	}
	var differ []string
	vm := s.VM() // a container's has no sizes
	for _, k := range slices.Sorted(maps.Keys(vm)) {
		got, ok := m.Labels[engine.SettingLabel(k)]
		if !ok && k == "clone" {
			got = "false" // from before setup asked
		}
		want := vm[k]
		if got == want {
			continue
		}
		// A label missing (or no number) is old 0: Resize sets it anew.
		old, _ := strconv.Atoi(got)
		n, _ := strconv.Atoi(want)
		switch {
		case !engine.Resizable(s.Backend, k):
			// The network or whatever else: the backend cannot change it.
			differ = append(differ, k)
		case k == "cpus":
			rs.CPUs = n
			rs.what = append(rs.what, sizeChange("cpus", got, want, ""))
		case k == "memory":
			rs.MemMiB = n
			rs.what = append(rs.what, sizeChange("memory", got, want, " MiB"))
		case k == "disk":
			if n < old {
				why = append(why, fmt.Sprintf("disk smaller, %s → %s GiB: a disk only grows, a smaller one is a new machine", got, want))
				continue
			}
			rs.DiskGiB = n
			rs.what = append(rs.what, sizeChange("disk", got, want, " GiB"))
		case k == "nested":
			nested := s.Nested
			rs.Nested = &nested
			rs.what = append(rs.what, sizeChange("nested", got, want, ""))
		case k == "balloon":
			balloon := s.Balloon
			rs.Balloon = &balloon
			rs.what = append(rs.what, sizeChange("balloon", got, want, ""))
		case k == "network":
			rs.Network = want
			rs.what = append(rs.what, sizeChange("network", got, want, ""))
		default:
			differ = append(differ, k)
		}
	}
	if len(differ) > 0 {
		why = append(why, strings.Join(differ, ", ")+" changed")
	}
	return why, rs
}

// resize is what of a machine's settings changed that its backend's
// Resize applies to it, stopped, without a new machine (replaceReasons,
// engine.Resizable).
type resize struct {
	CPUs, MemMiB, DiskGiB int    // the new values; 0: unchanged
	Nested, Balloon       *bool  // nil: unchanged
	Network               string // the network mode (vm; a container on netd's); "": unchanged
	// notLive says why the network mode does not change at once in the
	// running machine (engine.LiveNetwork), "" if it does or is not
	// running.
	notLive string
	// what says each change, e.g. "cpus 2 → 4".
	what []string
}

func (r resize) any() bool { return len(r.what) > 0 }

// restarts is what of r the running machine m takes only with a new
// start: r without a network mode it switches to at once.
func (r resize) restarts(m *engine.Machine) resize {
	if ok, _ := engine.LiveNetwork(m, r.Network); r.Network != "" && ok {
		return r.without("network")
	}
	return r
}

// without is r without its change of key ("network", ...: its what).
func (r resize) without(key string) resize {
	switch key {
	case "network":
		r.Network, r.notLive = "", ""
	case "cpus":
		r.CPUs = 0
	case "memory":
		r.MemMiB = 0
	case "disk":
		r.DiskGiB = 0
	case "nested":
		r.Nested = nil
	case "balloon":
		r.Balloon = nil
	}
	r.what = slices.DeleteFunc(slices.Clone(r.what), func(w string) bool { return strings.HasPrefix(w, key+" ") })
	return r
}

// String is the changes, e.g. "cpus 2 → 4, memory 4096 → 8192 MiB".
func (r resize) String() string { return strings.Join(r.what, ", ") }

// labels are the SettingLabels of the new values.
func (r resize) labels() map[string]string {
	l := map[string]string{}
	for k, v := range map[string]int{"cpus": r.CPUs, "memory": r.MemMiB, "disk": r.DiskGiB} {
		if v > 0 {
			l[engine.SettingLabel(k)] = strconv.Itoa(v)
		}
	}
	if r.Nested != nil {
		l[engine.SettingLabel("nested")] = strconv.FormatBool(*r.Nested)
	}
	if r.Balloon != nil {
		l[engine.SettingLabel("balloon")] = strconv.FormatBool(*r.Balloon)
	}
	if r.Network != "" {
		l[engine.SettingLabel("network")] = r.Network
	}
	return l
}

// apply resizes the stopped machine m (its backend's Resize).
func (r resize) apply(ctx context.Context, t *ui.Task, m *engine.Machine) error {
	t.Phase("resizing (%s)", r)
	s := engine.Sizes{CPUs: r.CPUs, MemMiB: r.MemMiB, DiskGiB: r.DiskGiB, Nested: r.Nested, Balloon: r.Balloon, Network: r.Network}
	return engine.BackendOf(m).Resize(ctx, t.Log(), m.Name, s, r.labels())
}

// failed is the replace reason of r that the backend refused with err,
// e.g. "disk 10 → 20 GiB could not be applied in place (…)".
func (r resize) failed(err error) string {
	return fmt.Sprintf("%s could not be applied in place (%v)", r, err)
}

// settleActions are what settle does to the machine and the user.
type settleActions struct {
	warn func(string)
	// resize applies a resize to the stopped machine (resize.apply).
	resize func(resize) error
	// confirm asks whether to replace it (confirmReplace; without a
	// terminal it is an error).
	confirm func(why []string) (bool, error)
	// keep: start --no, the replace question is answered no, not asked.
	keep bool
}

// settle decides what start does with p's machine m, why and rs its
// replaceReasons; true: replace it (replace: agreed already). A running
// one is used as it is, with a note. A stopped one takes new sizes as it
// is, without a question. If the backend refuses them (a refused resize
// changes nothing, labels neither, so the next start tries again), that
// is a reason to replace it as any other: the replace question decides
// (declined, it boots with its old sizes, with a warning); as it does
// when it is kept, outdated, and the sizes still fail. With keep (start
// --no) only the sizes' warning names what replaces it.
func settle(p *project.Project, m *engine.Machine, why []string, rs resize, replace bool, a settleActions) (bool, error) {
	switch {
	case m.Running() && len(why) > 0:
		// A running machine is used as it is: start never takes it away
		// from under whoever works in it.
		a.warn(outdated(p, changedKeys(why, rs)))
		return false, nil
	case m.Running():
		if rs.any() {
			a.warn(resized(p, rs))
		}
		return false, nil
	case len(why) == 0 && !rs.any():
		return false, nil
	}
	var failed string // the sizes the backend refused
	if len(why) == 0 {
		// Stopped: it takes the new sizes as it is, no question. Only a
		// vm machine has sizes (a container's settings have none,
		// another backend is a reason).
		err := a.resize(rs)
		if err == nil {
			return false, nil
		}
		if errors.Is(err, context.Canceled) {
			return false, err
		}
		failed, rs = rs.failed(err), resize{}
		why = []string{failed}
		if !replace && a.keep {
			a.warn(keptSizes(p, failed, false))
			return false, nil
		}
	}
	ok := replace
	if !ok {
		// Without the sizes: a kept machine takes them still.
		var err error
		if ok, err = a.confirm(why); err != nil {
			return false, err
		}
	}
	if ok {
		return true, nil
	}
	if rs.any() {
		// Kept as it is, outdated: the sizes it takes still.
		if err := a.resize(rs); errors.Is(err, context.Canceled) {
			return false, err
		} else if err != nil {
			failed = rs.failed(err)
		}
	}
	if failed != "" {
		a.warn(keptSizes(p, failed, !a.keep))
	}
	return false, nil
}

// keptSizes says that p's stopped machine boots with its old sizes, as
// failed (resize.failed), and how a new machine gets them; declined: the
// replace question was answered no, in a terminal (else start --no).
func keptSizes(p *project.Project, failed string, declined bool) string {
	if declined {
		return fmt.Sprintf("%s keeps its old sizes: %s (a new machine applies them: answer yes at the next %s)", p.Name, failed, ui.Cyan("vmchamp start"))
	}
	return fmt.Sprintf("%s keeps its old sizes: %s · %s", p.Name, failed, recreateHint(p, false))
}

// recreateHint says which command replaces p's machine without asking
// (start --recreate, after stop if it runs), and what of it stays.
func recreateHint(p *project.Project, running bool) string {
	stop, start := recreateCommands(p)
	if running {
		start = stop + " && " + start
	}
	stays := "the home stays"
	if p.Dir != "" {
		stays = "/work and the home stay"
	}
	return ui.Cyan(start) + " replaces it, " + stays
}

// sizeChange is "key old → new unit"; "key new unit" without an old one.
func sizeChange(key, old, new, unit string) string {
	if old == "" {
		return key + " " + new + unit
	}
	return key + " " + old + " → " + new + unit
}

// resized says that p's running machine is to get r: stop and start
// apply it.
func resized(p *project.Project, r resize) string {
	if r.notLive != "" {
		return fmt.Sprintf("%s: %s (%s: applies at the next start) · %s applies it", p.Name, r, r.notLive, ui.Cyan("vmchamp stop && vmchamp start"))
	}
	return fmt.Sprintf("%s: %s · %s applies it", p.Name, r, ui.Cyan("vmchamp stop && vmchamp start"))
}

// appliedWhen says when rs applies to p's machine m: at the next start,
// or, a running machine's network mode that changes in place
// (engine.LiveNetwork) and nothing else, by start at once.
func appliedWhen(m *engine.Machine, rs resize) string {
	if m != nil && m.Running() && rs.any() && !rs.restarts(m).any() {
		return "vmchamp start applies it at once"
	}
	if m != nil && m.Running() && rs.Network != "" {
		if _, why := engine.LiveNetwork(m, rs.Network); why != "" {
			return "applied at the next start: " + why
		}
	}
	return "applied at the next start"
}

// machineDiff is replaceReasons of p's machine m with s, and the
// features and base as they are now; madeByNewer's error for one of a
// newer vmchamp.
func machineDiff(p *project.Project, s *settings.Settings, m *engine.Machine) ([]string, resize, error) {
	if err := madeByNewer(p.Name, m); err != nil {
		// Not outdated: newer than this vmchamp, which keeps it as it is.
		return nil, resize{}, err
	}
	fs, _, _, _, err := projectFeatures(s)
	if err != nil {
		return nil, resize{}, err
	}
	why, rs := replaceReasons(m, s, p.User, machineHash(p, s, fs), "")
	return why, rs, nil
}

// changedKeys are why and the keys of rs as "… changed", for a machine
// that is replaced (which covers rs too).
func changedKeys(why []string, rs resize) []string {
	if !rs.any() {
		return why
	}
	var keys []string
	for _, w := range rs.what {
		k, _, _ := strings.Cut(w, " ")
		keys = append(keys, k)
	}
	return append(slices.Clip(why), strings.Join(keys, ", ")+" changed")
}

// appliesBy is the command that brings m to the settings, why and rs its
// replaceReasons: a running machine that differs must stop first (start
// never changes one under whoever works in it), unless it is only a
// network mode it switches to at once (engine.LiveNetwork); else start.
func appliesBy(m *engine.Machine, why []string, rs resize) string {
	if m != nil && m.Running() && (len(why) > 0 || rs.restarts(m).any()) {
		return "vmchamp stop && vmchamp start"
	}
	return "vmchamp start"
}

// outdated says that p's machine is outdated for why (replaceReasons), and
// what replaces it.
func outdated(p *project.Project, why []string) string {
	return fmt.Sprintf("%s is outdated (%s) · %s", p.Name, strings.Join(why, ", "), ui.Cyan("vmchamp stop && vmchamp start"))
}

// confirmReplace asks before a new VM replaces m, outdated for why: also
// with the home on the host, Docker's data (plan.DataVolume, on the VM's
// disk) and what was installed by hand go with it. ans answerYes (start
// --yes) is the answer yes; answerNo (--no) is no, m stays, with a
// warning naming what replaces it; without a terminal to ask (nor
// either), an error names --yes and --no.
func confirmReplace(ctx context.Context, t *ui.Task, p *project.Project, m *engine.Machine, why []string, ans answer) (bool, error) {
	switch ans {
	case answerYes:
		return true, nil
	case answerNo:
		t.Warn("%s is outdated (%s) · %s", p.Name, strings.Join(why, ", "), recreateHint(p, m.Running()))
		return false, nil
	}
	q := fmt.Sprintf("%s is outdated (%s). Replace it? %s", p.Name, strings.Join(why, ", "), replaceLoss(p, m))
	if !canAsk() {
		// m is stopped (settle), or runs without an ssh port (replaceNoSSH).
		return false, wouldAsk("start", q, "--yes or --no")
	}
	defer t.Ask()()
	return ui.Confirm(ctx, stdin, os.Stdout, q, false)
}

// replaceNoSSH decides about p's machine m, running (its ports are known
// only then): one without an ssh port is of no use, and a new machine of
// the same image gets one, no build needed. True: replace it, as confirm
// (confirmReplace) agreed; declined, it is an error.
func replaceNoSSH(p *project.Project, m *engine.Machine, confirm func(why []string) (bool, error)) (bool, error) {
	if m.HasSSH() {
		return false, nil
	}
	ok, err := confirm([]string{"it has no ssh port"})
	if err != nil {
		return false, err
	}
	if !ok {
		return false, fmt.Errorf("%s has no ssh port", p.VM())
	}
	return true, nil
}

// replaceLoss says what a new machine for m loses: all but /work (a
// scratch machine has none) and the home, if it lives on the host.
func replaceLoss(p *project.Project, m *engine.Machine) string {
	var kept []string
	if p.Dir != "" {
		kept = append(kept, "/work")
	}
	if m.Labels[engine.SettingLabel("persist")] == "true" {
		kept = append(kept, p.VMHome())
	}
	lost := "Everything in it is lost"
	if len(kept) > 0 {
		lost = "Everything outside " + strings.Join(kept, " and ") + " is lost"
	}
	return lost + ", Docker's containers, images and volumes too"
}
