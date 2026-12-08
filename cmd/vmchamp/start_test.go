package main

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// replaceReasons: a machine that matches has none; another hash, a newer
// image of the ref or another VM setting each give one.
func TestReplaceReasons(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir()) // for the bases record
	s := &settings.Settings{Backend: engine.BackendVM, CPUs: 4, MemMiB: 8192, DiskGiB: settings.DefaultDiskGiB, Network: engine.NetInternet}
	const ref = "vmchamp-base:abc"
	const docker, podman = "docker:7e1c", "podman:host:/var/lib/containers/storage"
	labels := func(change map[string]string) map[string]string {
		l := map[string]string{plan.HashLabel: "h", imageLabel: "img1", engineLabel: docker, refLabel: ref}
		for k, v := range s.VM() {
			l[engine.SettingLabel(k)] = v
		}
		maps.Copy(l, change)
		return l
	}
	if err := engine.SetBase(docker, ref, engine.Base{ID: "img1"}, false); err != nil {
		t.Fatal(err)
	}
	const deleted = "\x00delete"
	type cs = struct {
		name   string
		labels map[string]string
		want   []string
		rs     resize
	}
	cases := []cs{
		{"same", labels(nil), nil, resize{}},
		{"other hash", labels(map[string]string{plan.HashLabel: "old"}), []string{"a feature's manifest or the base changed"}, resize{}},
		{"no image label", labels(map[string]string{imageLabel: ""}), nil, resize{}},
		{"more memory", labels(map[string]string{engine.SettingLabel("memory"): "4096"}), nil,
			resize{MemMiB: 8192, what: []string{"memory 4096 → 8192 MiB"}}},
		{"less memory", labels(map[string]string{engine.SettingLabel("memory"): "16384"}), nil,
			resize{MemMiB: 8192, what: []string{"memory 16384 → 8192 MiB"}}},
		{"other cpus", labels(map[string]string{engine.SettingLabel("cpus"): "2"}), nil,
			resize{CPUs: 4, what: []string{"cpus 2 → 4"}}},
		{"no cpus label", labels(map[string]string{engine.SettingLabel("cpus"): deleted}), nil,
			resize{CPUs: 4, what: []string{"cpus 4"}}},
		{"smaller disk on the machine: grows", labels(map[string]string{engine.SettingLabel("disk"): "10"}), nil,
			resize{DiskGiB: 100, what: []string{"disk 10 → 100 GiB"}}},
		{"larger disk on the machine: a new one", labels(map[string]string{engine.SettingLabel("disk"): "200"}),
			[]string{"disk smaller, 200 → 100 GiB: a disk only grows, a smaller one is a new machine"}, resize{}},
		{"no disk label", labels(map[string]string{engine.SettingLabel("disk"): deleted}), nil,
			resize{DiskGiB: 100, what: []string{"disk 100 GiB"}}},
		{"all sizes and the hash", labels(map[string]string{plan.HashLabel: "old",
			engine.SettingLabel("cpus"): "8", engine.SettingLabel("memory"): "4096", engine.SettingLabel("disk"): "10"}),
			[]string{"a feature's manifest or the base changed"},
			resize{CPUs: 4, MemMiB: 8192, DiskGiB: 100, what: []string{"cpus 8 → 4", "disk 10 → 100 GiB", "memory 4096 → 8192 MiB"}}},
	}
	// Every other key (persist, clone) means a new machine; nested and
	// the network mode vm changes in place (nested below).
	for k := range s.VM() {
		if k != "cpus" && k != "memory" && k != "disk" && k != "nested" && k != "balloon" && k != "network" {
			cases = append(cases, cs{"other " + k, labels(map[string]string{engine.SettingLabel(k): "other"}), []string{k + " changed"}, resize{}})
		}
	}
	for _, mode := range []string{engine.NetAll, engine.NetFiltered, engine.NetClosed} {
		cases = append(cases, cs{"network " + mode, labels(map[string]string{engine.SettingLabel("network"): mode}), nil,
			resize{Network: engine.NetInternet, what: []string{"network " + mode + " → internet"}}})
	}
	cases = append(cases, cs{"no network label", labels(map[string]string{engine.SettingLabel("network"): deleted}), nil,
		resize{Network: engine.NetInternet, what: []string{"network internet"}}})
	// The hash and a network change: replaced, with the network.
	cases = append(cases, cs{"hash and network", labels(map[string]string{plan.HashLabel: "old", engine.SettingLabel("network"): engine.NetAll}),
		[]string{"a feature's manifest or the base changed"}, resize{Network: engine.NetInternet, what: []string{"network all → internet"}}})
	for _, c := range cases {
		for k, v := range c.labels {
			if v == deleted {
				delete(c.labels, k)
			}
		}
		m := &engine.Machine{Labels: c.labels, Backend: engine.BackendVM}
		got, rs := replaceReasons(m, s, "champ", "h", "")
		if !slices.Equal(got, c.want) || !reflect.DeepEqual(rs, c.rs) {
			t.Errorf("%s: %q %+v, want %q %+v", c.name, got, rs, c.want, c.rs)
		}
		if rs.any() {
			want := map[string]string{}
			for k, v := range map[string]int{"cpus": c.rs.CPUs, "memory": c.rs.MemMiB, "disk": c.rs.DiskGiB} {
				if v > 0 {
					want[engine.SettingLabel(k)] = strconv.Itoa(v)
				}
			}
			if c.rs.Network != "" {
				want[engine.SettingLabel("network")] = c.rs.Network
			}
			if !maps.Equal(rs.labels(), want) {
				t.Errorf("%s: labels %v, want %v", c.name, rs.labels(), want)
			}
		}
	}

	// Another engine (podman beside docker) built the same ref: not newer
	// for a machine of docker's image.
	if err := engine.SetBase(podman, ref, engine.Base{ID: "pimg"}, false); err != nil {
		t.Fatal(err)
	}
	md := &engine.Machine{Labels: labels(nil), Backend: engine.BackendVM}
	mp := &engine.Machine{Labels: labels(map[string]string{engineLabel: podman, imageLabel: "pimg"}), Backend: engine.BackendVM}
	nolabel := labels(nil)
	delete(nolabel, engineLabel)
	mn := &engine.Machine{Labels: nolabel, Backend: engine.BackendVM}
	for _, m := range []*engine.Machine{md, mp, mn} {
		if got, _ := replaceReasons(m, s, "champ", "h", ""); got != nil {
			t.Errorf("%q, both engines built: %q", m.Labels[engineLabel], got)
		}
	}

	// A build made img2 on docker (self rebuild, another project's
	// 7-day question): no reason by itself, start asks about the newer
	// base (offerNewerBase); newer for docker's machine only, one without
	// the engine label never has a newer base.
	if err := engine.SetBase(docker, ref, engine.Base{ID: "img2"}, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := replaceReasons(md, s, "champ", "h", ""); got != nil {
		t.Errorf("newer base: %q", got)
	}
	if eng, r, b, ok := newerBase(md.Labels); !ok || eng != docker || r != ref || b.ID != "img2" {
		t.Errorf("newerBase of docker's machine: %q %q %+v %v", eng, r, b, ok)
	}
	for _, m := range []*engine.Machine{mp, mn} {
		if got, _ := replaceReasons(m, s, "champ", "h", ""); got != nil {
			t.Errorf("%q after docker's build: %q", m.Labels[engineLabel], got)
		}
		if _, _, _, ok := newerBase(m.Labels); ok {
			t.Errorf("%q after docker's build: a newer base", m.Labels[engineLabel])
		}
	}
	// Agreed to (y): the newer base's ID as fresh is the reason.
	if got, _ := replaceReasons(md, s, "champ", "h", "img2"); !slices.Equal(got, []string{"newer image"}) {
		t.Errorf("newer base agreed: %q", got)
	}
	// A machine of an engine without a record of ref: nothing to compare.
	mo := &engine.Machine{Labels: labels(map[string]string{engineLabel: "docker:gone"}), Backend: engine.BackendVM}
	if got, _ := replaceReasons(mo, s, "champ", "h", ""); got != nil {
		t.Errorf("engine without a record: %q", got)
	}
	// A machine of an older ref (a vmchamp with other base instructions,
	// the same MachineRev): a build of the new ref does not outdate it,
	// nor does the record of its own ref going.
	mr := &engine.Machine{Labels: labels(map[string]string{refLabel: "vmchamp-base:older"}), Backend: engine.BackendVM}
	if got, _ := replaceReasons(mr, s, "champ", "h", ""); got != nil {
		t.Errorf("machine of an older ref: %q", got)
	}
	// This start built an image (the 7-day question): newer for every machine
	// of another, also of an older ref; not for one of it.
	for _, m := range []*engine.Machine{mr, md} {
		if got, _ := replaceReasons(m, s, "champ", "h", "img9"); !slices.Equal(got, []string{"newer image"}) {
			t.Errorf("%s, start built img9: %q", m.Labels[refLabel], got)
		}
	}
	mf := &engine.Machine{Labels: labels(map[string]string{imageLabel: "img2"}), Backend: engine.BackendVM}
	if got, _ := replaceReasons(mf, s, "champ", "h", "img2"); got != nil {
		t.Errorf("start built the machine's image: %q", got)
	}

	// Another backend: only that, the rest does not matter.
	m := &engine.Machine{Labels: labels(map[string]string{engine.SettingLabel("cpus"): "2"}), Backend: engine.BackendVM}
	c := *s
	c.Backend = engine.BackendContainer
	if got, rs := replaceReasons(m, &c, "champ", "h", ""); !slices.Equal(got, []string{"backend changed to container"}) || rs.any() {
		t.Errorf("other backend: %q %+v", got, rs)
	}
	// A container's settings: no sizes, nested to differ; nothing to
	// resize (only a vm resizes).
	c.CPUs, c.MemMiB, c.DiskGiB = 0, 0, 0
	cl := map[string]string{plan.HashLabel: "h", imageLabel: "img2", engine.SettingLabel("cpus"): "4", engine.ContainerRevLabel: engine.ContainerRev}
	c.Network = engine.NetAll
	for k, v := range c.VM() {
		cl[engine.SettingLabel(k)] = v
	}
	m = &engine.Machine{Labels: cl, Backend: engine.BackendContainer}
	if got, rs := replaceReasons(m, &c, "champ", "h", ""); got != nil || rs.any() {
		t.Errorf("container: %q %+v", got, rs)
	}
	// One of an older vmchamp (with CAP_SYS_ADMIN): a new one.
	delete(m.Labels, engine.ContainerRevLabel)
	if got, _ := replaceReasons(m, &c, "champ", "h", ""); !slices.Equal(got, []string{"container of an older vmchamp"}) {
		t.Errorf("container of an older vmchamp: %q", got)
	}
	m.Labels[engine.ContainerRevLabel] = engine.ContainerRev
	m.Labels[engine.SettingLabel("network")] = engine.NetFiltered
	// The network: in place, any mode.
	if got, rs := replaceReasons(m, &c, "champ", "h", ""); got != nil || rs.Network != engine.NetAll || rs.String() != "network filtered → all" {
		t.Errorf("container network in place: %q %+v", got, rs)
	}

	// vm resizes nested too.
	v := *s
	v.Backend, v.Nested = engine.BackendVM, true
	m = &engine.Machine{Labels: labels(map[string]string{imageLabel: "img2", engine.SettingLabel("cpus"): "2"}), Backend: engine.BackendVM}
	got, rs := replaceReasons(m, &v, "champ", "h", "")
	if got != nil || rs.CPUs != 4 || rs.Nested == nil || !*rs.Nested || rs.String() != "cpus 2 → 4, nested false → true" {
		t.Errorf("vm nested: %q %+v", got, rs)
	}
	if l := rs.labels(); l[engine.SettingLabel("nested")] != "true" || l[engine.SettingLabel("cpus")] != "4" || len(l) != 2 {
		t.Errorf("vm labels: %v", l)
	}
	// And the balloon (on by default; a machine from before it has no
	// label).
	v.Nested, v.Balloon = false, true
	for _, old := range []string{"false", ""} {
		lm := labels(map[string]string{imageLabel: "img2", engine.SettingLabel("balloon"): old})
		if old == "" {
			delete(lm, engine.SettingLabel("balloon"))
		}
		m = &engine.Machine{Labels: lm, Backend: engine.BackendVM}
		got, rs = replaceReasons(m, &v, "champ", "h", "")
		if got != nil || rs.Balloon == nil || !*rs.Balloon || rs.labels()[engine.SettingLabel("balloon")] != "true" {
			t.Errorf("vm balloon %q: %q %+v", old, got, rs)
		}
	}
}

// changedKeys: a replaced machine names the sizes too, by key.
func TestChangedKeys(t *testing.T) {
	rs := resize{CPUs: 4, DiskGiB: 30, what: []string{"cpus 2 → 4", "disk 20 → 30 GiB"}}
	why := []string{"nested changed"}
	if got, want := changedKeys(why, rs), []string{"nested changed", "cpus, disk changed"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := changedKeys(why, resize{}); !slices.Equal(got, why) {
		t.Errorf("no sizes: %q", got)
	}
	if len(why) != 1 {
		t.Errorf("why changed: %q", why)
	}
}

// staleSince: start offers a rebuild only past baseMaxAge, and not within
// baseMaxAge of being told to wait.
func TestStaleSince(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	day := 24 * time.Hour
	for _, c := range []struct {
		name string
		b    engine.Base
		want bool
	}{
		{"fresh", engine.Base{Built: ago(6 * day)}, false},
		{"old", engine.Base{Built: ago(8 * day)}, true},
		{"unknown", engine.Base{}, false},
		{"old, waiting", engine.Base{Built: ago(20 * day), Snoozed: ago(3 * day)}, false},
		{"old, waited", engine.Base{Built: ago(20 * day), Snoozed: ago(8 * day)}, true},
	} {
		if _, got := staleSince(c.b, now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// setupOffer: without a machine setup offers to start one, whatever the
// settings were; a running machine whose Linux or backend changed it
// offers to recreate; one with only new sizes to restart; else, a stopped
// machine too, nothing. A host that
// runs no machines is not looked at; a failed look is an error only for
// the recreate question, else nothing is offered.
func TestSetupOffer(t *testing.T) {
	deb := &settings.Settings{Distro: plan.Debian.Name, Backend: engine.BackendVM}
	fed := &settings.Settings{Distro: plan.Fedora.Name, Backend: engine.BackendVM}
	dock := &settings.Settings{Distro: plan.Debian.Name, Backend: engine.BackendContainer}
	debNoSudo := &settings.Settings{Distro: plan.Debian.Name, Backend: engine.BackendVM, NoSudo: true}
	running, stopped := &engine.Machine{State: "running"}, &engine.Machine{State: "stopped"}
	failed := errors.New("docker does not answer")
	// What replaceReasons would say, by the machine's labels.
	sized := map[string]string{"sized": "1"}
	both := map[string]string{"sized": "1", "nested": "1"}
	runningSized := &engine.Machine{State: "running", Labels: sized}
	runningBoth := &engine.Machine{State: "running", Labels: both}
	stoppedSized := &engine.Machine{State: "stopped", Labels: sized}
	diff := func(m *engine.Machine) (why []string, rs resize) {
		if m.Labels["sized"] != "" {
			rs = resize{CPUs: 4, what: []string{"cpus 2 → 4"}}
		}
		if m.Labels["nested"] != "" {
			why = []string{"nested changed"}
		}
		return why, rs
	}
	for _, c := range []struct {
		name       string
		cur, s     *settings.Settings
		noMachines bool
		m          *engine.Machine
		findErr    error
		want       offer
		wantErr    error
	}{
		{"first setup", nil, deb, false, nil, nil, offerStart, nil},
		{"no machine", deb, fed, false, nil, nil, offerStart, nil},
		{"no machine, same", deb, deb, false, nil, nil, offerStart, nil},
		{"running, same", deb, deb, false, running, nil, offerNone, nil},
		{"running, other linux", deb, fed, false, running, nil, offerRecreate, nil},
		{"running, other backend", deb, dock, false, running, nil, offerRecreate, nil},
		{"running, sudo off", deb, debNoSudo, false, running, nil, offerRecreate, nil},
		{"running, sudo on", debNoSudo, deb, false, running, nil, offerRecreate, nil},
		{"stopped, sudo off", deb, debNoSudo, false, stopped, nil, offerNone, nil},
		{"running, no settings before", nil, deb, false, running, nil, offerNone, nil},
		{"stopped, other linux", deb, fed, false, stopped, nil, offerNone, nil},
		{"stopped, same", deb, deb, false, stopped, nil, offerNone, nil},
		{"no machines here", nil, deb, true, nil, nil, offerNone, nil},
		{"no machines here, other linux", deb, fed, true, nil, failed, offerNone, nil},
		{"find fails, first setup", nil, deb, false, nil, failed, offerNone, nil},
		{"find fails, same", deb, deb, false, nil, failed, offerNone, nil},
		{"find fails, other linux", deb, fed, false, nil, failed, offerNone, failed},
		{"find fails, other backend", deb, dock, false, nil, failed, offerNone, failed},
		{"running, new sizes", deb, deb, false, runningSized, nil, offerRestart, nil},
		{"running, new sizes and nested", deb, deb, false, runningBoth, nil, offerNone, nil},
		{"running, new sizes, other linux", deb, fed, false, runningSized, nil, offerRecreate, nil},
		{"stopped, new sizes", deb, deb, false, stoppedSized, nil, offerNone, nil},
	} {
		looked := false
		find := func() (*engine.Machine, error) { looked = true; return c.m, c.findErr }
		got, m, err := setupOffer(c.cur, c.s, c.noMachines, find, diff)
		if got != c.want || !errors.Is(err, c.wantErr) || (c.wantErr == nil) != (err == nil) {
			t.Errorf("%s: %v, %v; want %v, %v", c.name, got, err, c.want, c.wantErr)
		}
		if c.noMachines && looked {
			t.Errorf("%s: looked for the machine on a host that runs none", c.name)
		}
		if (got == offerRecreate || got == offerRestart) && m != c.m {
			t.Errorf("%s: machine %v, want %v", c.name, m, c.m)
		}
	}
}

// appliesBy: a running machine that differs must stop first; a stopped
// one, or one that is as the settings ask, start is enough (setup's last
// line, status's hint).
// vmOn is a running vm machine in network mode.
func vmOn(mode string) *engine.Machine {
	return &engine.Machine{Backend: engine.BackendVM, State: "running", Vsock: mode == engine.NetClosed,
		Labels: map[string]string{engine.SettingLabel("network"): mode}}
}

// netTo is the resize of a machine in internet to network mode.
func netTo(mode string) resize {
	return resize{Network: mode, what: []string{"network internet → " + mode}}
}

func TestAppliesBy(t *testing.T) {
	running, stopped := &engine.Machine{State: "running"}, &engine.Machine{State: "stopped"}
	rs := resize{CPUs: 4, what: []string{"cpus 2 → 4"}}
	both := resize{CPUs: 4, Network: engine.NetAll, what: []string{"cpus 2 → 4", "network internet → all"}}
	const restart, start = "vmchamp stop && vmchamp start", "vmchamp start"
	for _, c := range []struct {
		name string
		m    *engine.Machine
		why  []string
		rs   resize
		want string
	}{
		{"no machine", nil, nil, resize{}, start},
		{"running, sizes", running, nil, rs, restart},
		{"running, outdated", running, []string{"nested changed"}, resize{}, restart},
		{"running, the same", running, nil, resize{}, start},
		{"stopped, sizes", stopped, nil, rs, start},
		{"stopped, outdated", stopped, []string{"nested changed"}, resize{}, start},
		// A running machine's network mode between internet, all and
		// filtered: start switches it at once; into closed only a restart.
		{"running, network", vmOn(engine.NetInternet), nil, netTo(engine.NetFiltered), start},
		{"running, network and sizes", vmOn(engine.NetInternet), nil, both, restart},
		{"running, network closed", vmOn(engine.NetInternet), nil, netTo(engine.NetClosed), restart},
	} {
		if got := appliesBy(c.m, c.why, c.rs); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// settle: a stopped machine takes new sizes without a question; one whose
// sizes the backend refuses is a machine to replace, the replace question
// decides; without a terminal that is an error (confirmReplace's), the
// machine stays as it is. A running one is left as it is.
func TestSettle(t *testing.T) {
	p := project.Scratch("toy")
	running, stopped := &engine.Machine{State: "running"}, &engine.Machine{State: "stopped"}
	rs := resize{CPUs: 64, what: []string{"cpus 2 → 64"}}
	refused := errors.New("cpus must be at most 16")
	const reason = "cpus 2 → 64 could not be applied in place (cpus must be at most 16)"
	// Answered no in a terminal: the next start asks again.
	const declined = "toy keeps its old sizes: " + reason + " (a new machine applies them: answer yes at the next vmchamp start)"
	// confirmReplace's error without a terminal (and --yes).
	noTerm := errors.New("start would ask: … pass --yes")
	for _, c := range []struct {
		name       string
		m          *engine.Machine
		why        []string
		replace    bool
		resizeErr  error
		noTerminal bool
		answer     bool
		// What settle did: replace; the replace question's reasons (nil:
		// not asked); resizes tried; a warning with this in it ("": none).
		want      bool
		wantAsked []string
		wantSizes int
		wantWarn  string
		wantErr   error
	}{
		{name: "resized", m: stopped, wantSizes: 1},
		{name: "resized, no terminal", m: stopped, noTerminal: true, wantSizes: 1},
		{name: "refused, replaced", m: stopped, resizeErr: refused, answer: true,
			want: true, wantAsked: []string{reason}, wantSizes: 1},
		{name: "refused, kept", m: stopped, resizeErr: refused,
			wantAsked: []string{reason}, wantSizes: 1, wantWarn: declined},
		{name: "refused, no terminal", m: stopped, resizeErr: refused, noTerminal: true,
			wantAsked: []string{reason}, wantSizes: 1, wantErr: noTerm},
		{name: "refused, replace agreed", m: stopped, resizeErr: refused, replace: true, want: true, wantSizes: 1},
		{name: "refused, replace agreed, no terminal", m: stopped, resizeErr: refused, replace: true, noTerminal: true, want: true, wantSizes: 1},
		{name: "refused, canceled", m: stopped, resizeErr: context.Canceled, wantSizes: 1, wantErr: context.Canceled},
		{name: "outdated, replaced", m: stopped, why: []string{"nested changed"}, answer: true,
			want: true, wantAsked: []string{"nested changed"}},
		{name: "outdated, kept", m: stopped, why: []string{"nested changed"},
			wantAsked: []string{"nested changed"}, wantSizes: 1},
		{name: "outdated, kept, refused", m: stopped, why: []string{"nested changed"}, resizeErr: refused,
			wantAsked: []string{"nested changed"}, wantSizes: 1, wantWarn: declined},
		{name: "outdated, no terminal", m: stopped, why: []string{"nested changed"}, resizeErr: refused, noTerminal: true,
			wantAsked: []string{"nested changed"}, wantErr: noTerm},
		{name: "running", m: running, wantWarn: "toy: cpus 2 → 64"},
		{name: "running, outdated", m: running, why: []string{"nested changed"}, wantWarn: "toy is outdated (nested changed, cpus changed)"},
	} {
		var warns []string
		var asked []string
		sizes := 0
		got, err := settle(p, c.m, c.why, rs, c.replace, settleActions{
			warn:   func(s string) { warns = append(warns, s) },
			resize: func(r resize) error { sizes++; return c.resizeErr },
			confirm: func(why []string) (bool, error) {
				asked = why
				if c.noTerminal {
					return false, noTerm
				}
				return c.answer, nil
			},
		})
		if got != c.want || !errors.Is(err, c.wantErr) || (err == nil) != (c.wantErr == nil) {
			t.Errorf("%s: %v, %v; want %v, %v", c.name, got, err, c.want, c.wantErr)
		}
		if !slices.Equal(asked, c.wantAsked) {
			t.Errorf("%s: asked %q, want %q", c.name, asked, c.wantAsked)
		}
		if sizes != c.wantSizes {
			t.Errorf("%s: %d resizes, want %d", c.name, sizes, c.wantSizes)
		}
		if w := strings.Join(warns, "\n"); (c.wantWarn == "") != (w == "") || !strings.Contains(w, c.wantWarn) || strings.Count(w, "keeps its old sizes") > 1 {
			t.Errorf("%s: warned %q, want %q", c.name, w, c.wantWarn)
		}
	}
}

// The replace question names what survives: /work only for a project,
// the home where it lives on the host.
func TestReplaceLoss(t *testing.T) {
	persist := &engine.Machine{Labels: map[string]string{engine.SettingLabel("persist"): "true"}}
	bare := &engine.Machine{Labels: map[string]string{}}
	proj := &project.Project{Dir: "/x/app", Name: "app", User: "max"}
	scratch := &project.Project{Name: "tmp", User: "max"}
	const docker = ", Docker's containers, images and volumes too"
	for _, c := range []struct {
		p    *project.Project
		m    *engine.Machine
		want string
	}{
		{proj, persist, "Everything outside /work and /home/max is lost" + docker},
		{proj, bare, "Everything outside /work is lost" + docker},
		{scratch, persist, "Everything outside /home/max is lost" + docker},
		{scratch, bare, "Everything in it is lost" + docker},
	} {
		if got := replaceLoss(c.p, c.m); got != c.want {
			t.Errorf("replaceLoss(%q, %v) = %q, want %q", c.p.Dir, c.m.Labels, got, c.want)
		}
	}
}

// A base of another timezone or locale is another owner's: its build
// (SetBase with replace) keeps the record of the normal base, while a
// rebuild of the same variant replaces it.
func TestBaseOwnerVariants(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p := &project.Project{Dir: "/p", Name: "p", User: "max", UID: 1000, GID: 1000}
	normal := &settings.Settings{Backend: engine.BackendContainer, Distro: "debian", Timezone: "Europe/Berlin", Locale: "de_DE.UTF-8"}
	fiji := *normal
	fiji.Timezone = "Pacific/Fiji"
	vm := *normal
	vm.Backend = engine.BackendVM
	if baseOwner(p, normal) == baseOwner(p, &fiji) || baseOwner(p, normal) == baseOwner(p, &vm) {
		t.Fatalf("owners: %q %q %q", baseOwner(p, normal), baseOwner(p, &fiji), baseOwner(p, &vm))
	}
	git := *normal
	git.GitName = "Max"
	if baseOwner(p, normal) != baseOwner(p, &git) {
		t.Error("the git identity makes another owner")
	}
	const e = "docker:d"
	set := func(ref string, s *settings.Settings, id string) {
		t.Helper()
		if err := engine.SetBase(e, ref, engine.Base{ID: id, Owner: baseOwner(p, s), Disk: id}, true); err != nil {
			t.Fatal(err)
		}
	}
	set(baseRef(p, normal), normal, "n1")
	set(baseRef(p, &fiji), &fiji, "f1")
	if b, ok := engine.LookupBase(e, baseRef(p, normal)); !ok || b.ID != "n1" {
		t.Errorf("the Fiji build dropped the normal base: %+v %v", b, ok)
	}
	set("vmchamp-base:newer", normal, "n2")
	if _, ok := engine.LookupBase(e, baseRef(p, normal)); ok {
		t.Error("a rebuild of the normal base kept its older record")
	}
	if b, ok := engine.LookupBase(e, baseRef(p, &fiji)); !ok || b.ID != "f1" {
		t.Errorf("a rebuild of the normal base dropped Fiji's: %+v %v", b, ok)
	}
}

// machineBase finds the record of a machine's engine, none without the label.
func TestMachineBase(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const ref, docker, podman = "vmchamp-base:abc", "docker:d", "podman:h:/p"
	engine.SetBase(docker, ref, engine.Base{ID: "d1", Built: "2026-11-01T00:00:00Z"}, false)
	engine.SetBase(podman, ref, engine.Base{ID: "p1", Built: "2026-11-02T00:00:00Z"}, false)
	for _, c := range []struct {
		labels  map[string]string
		eng, id string
	}{
		{map[string]string{engineLabel: docker, imageLabel: "d0"}, docker, "d1"},
		{map[string]string{engineLabel: podman, imageLabel: "p1"}, podman, "p1"},
		// Without the label: no record, whichever engine has its image.
		{map[string]string{imageLabel: "d1"}, "", ""},
		{map[string]string{engineLabel: "docker:x", imageLabel: "p1"}, "docker:x", ""},
	} {
		e, b, ok := machineBase(&engine.Machine{Labels: c.labels}, ref)
		if e != c.eng || b.ID != c.id || ok != (c.id != "") {
			t.Errorf("%v: %q %+v %v", c.labels, e, b, ok)
		}
	}
}

// replaceNoSSH: a machine with a way to its sshd stays, without asking;
// one without is replaced if confirm agrees, else it is an error.
func TestReplaceNoSSH(t *testing.T) {
	p := &project.Project{Name: "app", Dir: "/src/app"}
	ssh := []engine.PortMapping{{Guest: 22, Host: 40022, Protocol: "tcp"}}
	isolated := map[string]string{engine.SettingLabel("network"): engine.NetClosed}
	none := &engine.Machine{Name: p.VM(), State: "running", Backend: engine.BackendContainer,
		PortMappings: []engine.PortMapping{{Guest: 80, Host: 8080, Protocol: "tcp"}}}
	for _, m := range []*engine.Machine{
		{Name: p.VM(), State: "running", Backend: engine.BackendContainer, PortMappings: ssh},
		{Name: p.VM(), State: "running", Backend: engine.BackendContainer, Labels: isolated}, // sshd by exec
		{Name: p.VM(), State: "running", Backend: engine.BackendVM, Vsock: true},             // vsock
	} {
		ok, err := replaceNoSSH(p, m, func([]string) (bool, error) {
			t.Errorf("%+v: asked", m)
			return true, nil
		})
		if ok || err != nil {
			t.Errorf("%+v: %v %v", m, ok, err)
		}
	}
	var asked []string
	ok, err := replaceNoSSH(p, none, func(why []string) (bool, error) { asked = why; return true, nil })
	if !ok || err != nil || !slices.Equal(asked, []string{"it has no ssh port"}) {
		t.Errorf("agreed: %v %v, asked %q", ok, err, asked)
	}
	ok, err = replaceNoSSH(p, none, func([]string) (bool, error) { return false, nil })
	if ok || err == nil || !strings.Contains(err.Error(), "has no ssh port") {
		t.Errorf("declined: %v %v", ok, err)
	}
	if _, err := replaceNoSSH(p, none, func([]string) (bool, error) { return false, context.Canceled }); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

// Without a terminal and without settings, start makes nothing (no
// defaults): it says to run setup in a terminal or with KEY=VALUE (a
// scratch machine: scratch in a terminal); with settings it goes on.
func TestEnsureSettingsNoTerminal(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	defer func(f *os.File) { os.Stdin = f }(os.Stdin)
	os.Stdin = null

	p := &project.Project{Name: "app", Dir: t.TempDir(), User: "dev"}
	_, err = ensureSettings(context.Background(), p)
	if err == nil || !strings.Contains(err.Error(), "app has no settings yet: setup needs a terminal, or settings: vmchamp setup "+p.Dir+" KEY=VALUE…") {
		t.Errorf("project: %v", err)
	}
	path, _ := p.SettingsFile()
	if _, err := os.Stat(path); err == nil {
		t.Error("settings saved")
	}
	if _, err := ensureSettings(context.Background(), project.Scratch("tmp1")); err == nil || !strings.Contains(err.Error(), "vmchamp scratch tmp1") {
		t.Errorf("scratch: %v", err)
	}
	s := &settings.Settings{Backend: engine.BackendContainer, Network: engine.NetAll}
	if err := s.Save(path, p.Dir); err != nil {
		t.Fatal(err)
	}
	if got, err := ensureSettings(context.Background(), p); err != nil || got.Backend != engine.BackendContainer {
		t.Errorf("saved: %+v %v", got, err)
	}
}

// A running machine's network mode: what of it start switches at once,
// what waits for a restart and says why.
func TestNetworkResize(t *testing.T) {
	both := resize{CPUs: 4, Network: engine.NetAll, what: []string{"cpus 2 → 4", "network internet → all"}}
	if r := both.without("network"); r.Network != "" || r.String() != "cpus 2 → 4" || r.CPUs != 4 {
		t.Errorf("without network: %+v", r)
	}
	if r := both.without("cpus"); r.CPUs != 0 || r.String() != "network internet → all" {
		t.Errorf("without cpus: %+v", r)
	}
	if both.String() != "cpus 2 → 4, network internet → all" {
		t.Errorf("without changed r: %s", both)
	}
	m := vmOn(engine.NetInternet)
	if r := both.restarts(m); r.String() != "cpus 2 → 4" {
		t.Errorf("restarts: %s", r)
	}
	if r := netTo(engine.NetClosed).restarts(m); r.Network != engine.NetClosed {
		t.Errorf("closed at once: %+v", r)
	}
	if got := appliedWhen(m, netTo(engine.NetFiltered)); got != "vmchamp start applies it at once" {
		t.Errorf("filtered: %q", got)
	}
	if got := appliedWhen(m, netTo(engine.NetClosed)); got != "applied at the next start: network closed has no network card" {
		t.Errorf("closed: %q", got)
	}
	if got := appliedWhen(&engine.Machine{State: "stopped"}, netTo(engine.NetAll)); got != "applied at the next start" {
		t.Errorf("stopped: %q", got)
	}
	p := &project.Project{Name: "p"}
	r := netTo(engine.NetClosed)
	r.notLive = "network closed has no network card"
	if got := resized(p, r); !strings.Contains(got, "network internet → closed (network closed has no network card: applies at the next start)") {
		t.Errorf("resized: %q", got)
	}
}

// The phases of start that change a machine's disk: a resize names
// what changes, a base without its vm disk makes it first. (Both fail
// at once here: a name and an ID no machine or base can have.)
func TestStartDiskPhases(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var phases strings.Builder
	task := ui.NewLineTask("app", time.Now(), &phases, io.Discard)
	r := resize{CPUs: 4, what: []string{"cpus 2 → 4"}}
	if err := r.apply(context.Background(), task, &engine.Machine{Name: "no/such", Backend: engine.BackendVM}); err == nil {
		t.Error("resize of no machine: no error")
	}
	c := &engineConn{vm: &engine.VMEngine{}}
	if _, err := ensureVMDisk(context.Background(), task, c, &settings.Settings{}, "vmchamp-base:x", engine.Base{ID: "sha256:no/such"}, false); err == nil {
		t.Error("disk of no image: no error")
	}
	if want := "app: resizing (cpus 2 → 4)\napp: making the disk\n"; phases.String() != want {
		t.Errorf("phases %q, want %q", phases.String(), want)
	}
}
