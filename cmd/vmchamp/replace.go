package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/custom"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// replaceReasons says why m needs a new machine (why), and which changes
// a stopped machine can take in place (rs). A new machine is needed for a
// different hash (plan.MachineHash), a fresh image ("" if none), a smaller
// disk or a setting engine.Resizable rejects. A new base alone does not
// count while plan.MachineRev stays; ssh key and git identity are set on
// every start (plan.Setup).
func replaceReasons(m *engine.Machine, s *settings.Settings, user, hash, fresh string) (why []string, rs resize) {
	if m.Backend != s.Backend {
		// A new backend means a new machine; nothing else matters.
		return []string{"backend changed to " + s.Backend}, resize{}
	}
	if olderMachine(m) {
		why = append(why, m.Caps().Noun+" of an older vmchamp")
	}
	if engine.NixVolumeMissing(m) {
		why = append(why, "the Nix store gets a volume of its own")
	}
	userChanged := m.Labels[userLabel] != "" && m.Labels[userLabel] != user
	if userChanged {
		why = append(why, "user name "+m.Labels[userLabel]+" → "+user)
	}
	if m.Labels[plan.HashLabel] != hash {
		if !userChanged {
			why = append(why, "features or base")
		}
	} else if fresh != "" && m.Labels[imageLabel] != fresh {
		why = append(why, "newer image")
	}
	var differ []string
	vm := s.VM() // a container's has no sizes
	for _, k := range slices.Sorted(maps.Keys(vm)) {
		got := m.Labels[engine.SettingLabel(k)]
		want := vm[k]
		if got == want {
			continue
		}
		// A missing or non-numeric label counts as 0; Resize sets it.
		old, _ := strconv.Atoi(got)
		n, _ := strconv.Atoi(want)
		switch {
		case !engine.Resizable(s.Backend, k):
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
		case k == "usb":
			on := want == "true"
			rs.USB = &on
			rs.what = append(rs.what, "usb controller added")
		case k == "gpu_memory":
			n := n
			rs.GPUMem = &n
			rs.what = append(rs.what, sizeChange("gpu_memory", got, want, " MiB"))
		case k == "gpu":
			g := want
			rs.GPU = &g
			rs.what = append(rs.what, sizeChange("gpu", cmp.Or(got, engine.GPUOff), want, ""))
		case k == "network":
			rs.Network = want
			rs.what = append(rs.what, sizeChange("network", got, want, ""))
		case k == "mounts":
			vols := []string{}
			if want != "" {
				vols = strings.Split(want, ",") // mounts.Key's
			}
			rs.Mounts = &vols
			rs.what = append(rs.what, "mounts changed")
		default:
			differ = append(differ, k)
		}
	}
	if got := m.Labels[engine.SettingLabel("gpu")]; got != "" && vm["gpu"] == "" && m.Caps().Kind == engine.KindVM {
		// gpu = off: settings.VM has no key then (machines without a
		// GPU stay as they are), so its label alone says it had one.
		off := ""
		rs.GPU = &off
		rs.what = append(rs.what, sizeChange("gpu", got, engine.GPUOff, ""))
	}
	if got := m.Labels[engine.SettingLabel("gpu_memory")]; got != "" && got != "0" && vm["gpu_memory"] == "" && vm["gpu"] != "" {
		// Back to the default: no key in settings.VM either.
		zero := 0
		rs.GPUMem = &zero
		rs.what = append(rs.what, sizeChange("gpu_memory", got, "default", ""))
	}
	if len(differ) > 0 {
		why = append(why, strings.Join(differ, ", ")+" changed")
	}
	// A container on a rootless engine has the device nodes it was made
	// with, bound by path at each start: one no longer picked (or now
	// another device's) needs a new machine.
	if got := m.Labels[engine.USBNodesLabel]; got != "" {
		now := usbNodesNow(s.DeviceSpecs())
		for _, n := range strings.Split(got, ",") {
			if !slices.Contains(now, n) {
				why = append(why, "devices changed ("+n+" is no picked device now)")
				break
			}
		}
	}
	return why, rs
}

// olderMachine tells whether m is of an older vmchamp: the revision of its
// backend (engine.ContainerRev) went up since it was made. Until start
// replaces it, it has what it was made with, the guest binary too.
func olderMachine(m *engine.Machine) bool {
	c := m.Caps()
	return c.RevLabel != "" && m.Labels[c.RevLabel] != c.Rev
}

// usbNodesNow is usableNodes, stubbed in tests.
var usbNodesNow = usableNodes

// resize holds setting changes the backend's Resize applies to a stopped
// machine in place.
type resize struct {
	CPUs, MemMiB, DiskGiB int     // the new values; 0: unchanged
	Nested, Balloon, USB  *bool   // nil: unchanged
	GPU                   *string // the new setting gpu ("" off); nil: unchanged
	GPUMem                *int    // the new setting gpu_memory (0 the default); nil: unchanged
	Network               string  // the network mode (vm; a container on netd's); "": unchanged
	// Mounts are the vm's new volumes of the setting mounts (mounts.Key
	// split); nil: unchanged.
	Mounts *[]string
	// notLive says why a running machine cannot switch network mode live
	// (engine.LiveNetwork); "" otherwise.
	notLive string
	// what says each change, e.g. "cpus 2 → 4".
	what []string
}

func (r resize) any() bool { return len(r.what) > 0 }

// restarts is the part of r that needs a restart of the running machine m.
func (r resize) restarts(m *engine.Machine) resize {
	if ok, _ := engine.LiveNetwork(m, r.Network); r.Network != "" && ok {
		return r.without("network")
	}
	return r
}

// without is r without the change of key.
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
	case "usb":
		r.USB = nil
	case "gpu":
		r.GPU = nil
	case "gpu_memory":
		r.GPUMem = nil
	case "mounts":
		r.Mounts = nil
	}
	r.what = slices.DeleteFunc(slices.Clone(r.what), func(w string) bool { return strings.HasPrefix(w, key+" ") })
	return r
}

// String is the changes, e.g. "cpus 2 → 4, memory 4096 → 8192 MiB".
func (r resize) String() string { return strings.Join(r.what, ", ") }

// labels are the SettingLabels for the new values.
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
	if r.USB != nil {
		l[engine.SettingLabel("usb")] = strconv.FormatBool(*r.USB)
	}
	if r.GPU != nil {
		l[engine.SettingLabel("gpu")] = *r.GPU
	}
	if r.GPUMem != nil {
		l[engine.SettingLabel("gpu_memory")] = strconv.Itoa(*r.GPUMem)
	}
	if r.Network != "" {
		l[engine.SettingLabel("network")] = r.Network
	}
	if r.Mounts != nil {
		l[engine.SettingLabel("mounts")] = strings.Join(*r.Mounts, ",")
	}
	return l
}

// apply resizes the stopped machine m.
func (r resize) apply(ctx context.Context, t *ui.Task, m *engine.Machine) error {
	t.Phase("resizing (%s)", r)
	s := engine.Sizes{CPUs: r.CPUs, MemMiB: r.MemMiB, DiskGiB: r.DiskGiB, Nested: r.Nested, Balloon: r.Balloon, USB: r.USB, GPU: r.GPU, GPUMem: r.GPUMem, Network: r.Network, Mounts: r.Mounts}
	return engine.BackendOf(m).Resize(ctx, t.Log(), m.Name, s, r.labels())
}

// failed is the replace reason for a resize the backend refused with err.
func (r resize) failed(err error) string {
	return fmt.Sprintf("%s could not be applied in place (%v)", r, err)
}

// settleActions are settle's side effects, stubbed in tests.
type settleActions struct {
	warn func(string)
	// resize is resize.apply.
	resize func(resize) error
	// confirm is confirmReplace.
	confirm func(why []string) (bool, error)
	// keep is start --no: answer no without asking.
	keep bool
}

// settle decides whether start replaces p's machine m (true). A running
// machine is left alone with a warning. A stopped one is resized without
// asking; a refused resize changes nothing (the next start retries) and
// becomes a replace reason, asked like any other.
func settle(p *project.Project, m *engine.Machine, why []string, rs resize, replace bool, a settleActions) (bool, error) {
	switch {
	case m.Alive() && len(why) > 0:
		// Never replace a machine someone may be working in.
		a.warn(outdated(p, changedKeys(why, rs)))
		return false, nil
	case m.Alive():
		if rs.any() {
			a.warn(resized(p, rs))
		}
		return false, nil
	case len(why) == 0 && !rs.any():
		return false, nil
	}
	var failed string // the sizes the backend refused
	if len(why) == 0 {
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
		// why excludes rs: a kept machine still gets resized below.
		var err error
		if ok, err = a.confirm(why); err != nil {
			return false, err
		}
	}
	if ok {
		return true, nil
	}
	if rs.any() {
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

// keptSizes warns that p's machine keeps its old sizes and how a new one
// gets them; declined: the user answered no (else start --no).
func keptSizes(p *project.Project, failed string, declined bool) string {
	if declined {
		return fmt.Sprintf("%s keeps its old sizes: %s (a new machine applies them: answer yes at the next %s)", p.Name, failed, ui.Cyan("vmchamp start"+hereOpt(p)))
	}
	return fmt.Sprintf("%s keeps its old sizes: %s · %s", p.Name, failed, recreateHint(p, false))
}

// recreateHint names the command that replaces p's machine without asking,
// and what survives.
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

// sizeChange is "key old → new unit", or "key new unit" without old.
func sizeChange(key, old, new, unit string) string {
	if old == "" {
		return key + " " + new + unit
	}
	return key + " " + old + " → " + new + unit
}

// resized says that p's running machine needs a restart to get r.
func resized(p *project.Project, r resize) string {
	if r.notLive != "" {
		return fmt.Sprintf("%s: %s (%s: applies at the next start) · %s applies it", p.Name, r, r.notLive, ui.Cyan(restartCmd(hereOpt(p))))
	}
	return fmt.Sprintf("%s: %s · %s applies it", p.Name, r, ui.Cyan(restartCmd(hereOpt(p))))
}

// appliedWhen says when rs applies to m: at once for a live network
// switch alone (engine.LiveNetwork), else at the next start.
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

// machineDiff is replaceReasons for m against s and the current features;
// an error if a newer vmchamp made m.
func machineDiff(p *project.Project, s *settings.Settings, m *engine.Machine) ([]string, resize, error) {
	if err := madeByNewer(p.Name, m); err != nil {
		return nil, resize{}, err
	}
	fs, _, _, _, err := projectFeatures(s)
	if err != nil {
		return nil, resize{}, err
	}
	_, sc, err := projectCustom(p)
	if err != nil {
		return nil, resize{}, err
	}
	// With the mounts as start finds them now (none it could not take:
	// start says why then).
	rsv := *s
	resolveMounts(p, &rsv)
	why, rs := replaceReasons(m, &rsv, p.User, machineHash(p, s, fs), "")
	return append(why, customChanged(m, custom.Hash(sc.LayerBody))...), rs, nil
}

// changedKeys is why plus rs's keys as "… changed".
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

// appliesBy is the command that brings m up to date: a running machine
// must stop first (start never changes one in use), unless only a live
// network switch is needed. opt: hereOpt.
func appliesBy(m *engine.Machine, why []string, rs resize, opt string) string {
	if m != nil && m.Alive() && (len(why) > 0 || rs.restarts(m).any()) {
		return restartCmd(opt)
	}
	return "vmchamp start" + opt
}

// outdated warns that p's machine has updates and how to rebuild it.
func outdated(p *project.Project, why []string) string {
	return fmt.Sprintf("%s has updates (%s) · %s", p.Name, strings.Join(why, ", "), ui.Cyan(restartCmd(hereOpt(p))))
}

// confirmReplace asks before replacing m: Docker's data (plan.DataVolume)
// and anything installed by hand are lost even with the home on the host.
// ans answers --yes/--no; without either and no terminal it is an error.
func confirmReplace(ctx context.Context, t *ui.Task, p *project.Project, m *engine.Machine, why []string, ans answer) (bool, error) {
	switch ans {
	case answerYes:
		return true, nil
	case answerNo:
		t.Warn("%s has updates (%s) · %s", p.Name, strings.Join(why, ", "), recreateHint(p, m.Alive()))
		return false, nil
	}
	q := fmt.Sprintf("%s has updates (%s). Rebuild it? %s", p.Name, strings.Join(why, ", "), replaceLoss(p, m))
	if !canAsk() {
		// m is stopped (settle), or runs without an ssh port (replaceNoSSH).
		return false, wouldAsk(q, "--yes or --no")
	}
	defer t.Ask()()
	return ui.Confirm(ctx, stdin, os.Stdout, q, false)
}

// replaceNoSSH decides whether to replace the running m that has no ssh
// port (ports are known only while running); a new machine of the same
// image gets one without a build. Declining is an error.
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

// replaceLoss says what replacing m loses: all but /work and a persisted
// home.
func replaceLoss(p *project.Project, m *engine.Machine) string {
	var kept []string
	if p.Dir != "" {
		kept = append(kept, "/work")
	}
	if m.Labels[engine.SettingLabel("persist")] == "true" {
		kept = append(kept, p.VMHome())
	}
	if len(kept) == 0 {
		return "Everything in it is rebuilt (Docker data too)"
	}
	verb := "stays"
	if len(kept) > 1 {
		verb = "stay"
	}
	return strings.Join(kept, " and ") + " " + verb + ", everything else is rebuilt (Docker data too)"
}
