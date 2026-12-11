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

// A matching machine has no replace reasons; a new hash, a newer image or
// a changed VM setting each give one.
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
		{"other hash", labels(map[string]string{plan.HashLabel: "old"}), []string{"features or base"}, resize{}},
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
			[]string{"features or base"},
			resize{CPUs: 4, MemMiB: 8192, DiskGiB: 100, what: []string{"cpus 8 → 4", "disk 10 → 100 GiB", "memory 4096 → 8192 MiB"}}},
	}
	// Other keys (persist, clone) need a new machine; network and nested
	// change in place on vm.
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
	cases = append(cases, cs{"hash and network", labels(map[string]string{plan.HashLabel: "old", engine.SettingLabel("network"): engine.NetAll}),
		[]string{"features or base"}, resize{Network: engine.NetInternet, what: []string{"network all → internet"}}})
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

	// Podman building the same ref is not newer for a docker machine.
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

	// A newer base on docker is no reason by itself (start offers it via
	// offerNewerBase); only docker's machine sees it, an unlabelled one never.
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
	// Accepted: the newer base as fresh is the reason.
	if got, _ := replaceReasons(md, s, "champ", "h", "img2"); !slices.Equal(got, []string{"newer image"}) {
		t.Errorf("newer base agreed: %q", got)
	}
	mo := &engine.Machine{Labels: labels(map[string]string{engineLabel: "docker:gone"}), Backend: engine.BackendVM}
	if got, _ := replaceReasons(mo, s, "champ", "h", ""); got != nil {
		t.Errorf("engine without a record: %q", got)
	}
	// An older ref with the same MachineRev is not outdated by a build of
	// the new ref, nor by its own ref's record going away.
	mr := &engine.Machine{Labels: labels(map[string]string{refLabel: "vmchamp-base:older"}), Backend: engine.BackendVM}
	if got, _ := replaceReasons(mr, s, "champ", "h", ""); got != nil {
		t.Errorf("machine of an older ref: %q", got)
	}
	// An image this start built is newer for every machine of another
	// image, including older refs.
	for _, m := range []*engine.Machine{mr, md} {
		if got, _ := replaceReasons(m, s, "champ", "h", "img9"); !slices.Equal(got, []string{"newer image"}) {
			t.Errorf("%s, start built img9: %q", m.Labels[refLabel], got)
		}
	}
	mf := &engine.Machine{Labels: labels(map[string]string{imageLabel: "img2"}), Backend: engine.BackendVM}
	if got, _ := replaceReasons(mf, s, "champ", "h", "img2"); got != nil {
		t.Errorf("start built the machine's image: %q", got)
	}

	// A backend change is the only reason reported.
	m := &engine.Machine{Labels: labels(map[string]string{engine.SettingLabel("cpus"): "2"}), Backend: engine.BackendVM}
	c := *s
	c.Backend = engine.BackendContainer
	if got, rs := replaceReasons(m, &c, "champ", "h", ""); !slices.Equal(got, []string{"backend changed to container"}) || rs.any() {
		t.Errorf("other backend: %q %+v", got, rs)
	}
	// Containers have no sizes and never resize.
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
	// An older container (with CAP_SYS_ADMIN) is replaced.
	delete(m.Labels, engine.ContainerRevLabel)
	if got, _ := replaceReasons(m, &c, "champ", "h", ""); !slices.Equal(got, []string{"container of an older vmchamp"}) {
		t.Errorf("container of an older vmchamp: %q", got)
	}
	m.Labels[engine.ContainerRevLabel] = engine.ContainerRev
	m.Labels[engine.SettingLabel("network")] = engine.NetFiltered
	// The network changes in place, any mode.
	if got, rs := replaceReasons(m, &c, "champ", "h", ""); got != nil || rs.Network != engine.NetAll || rs.String() != "network filtered → all" {
		t.Errorf("container network in place: %q %+v", got, rs)
	}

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
	// Balloon is on by default; a machine without the label resizes too.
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

// A replaced machine's reasons name the resized keys too.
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

// A rebuild is offered only past baseMaxAge, and not within baseMaxAge of
// being told to wait.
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

// setupOffer: start without a machine; recreate a running machine whose
// Linux or backend changed; restart one with only new sizes; else nothing.
// A failed lookup is an error only for the recreate question.
func TestSetupOffer(t *testing.T) {
	deb := &settings.Settings{Distro: plan.Debian.Name, Backend: engine.BackendVM}
	fed := &settings.Settings{Distro: plan.Fedora.Name, Backend: engine.BackendVM}
	dock := &settings.Settings{Distro: plan.Debian.Name, Backend: engine.BackendContainer}
	debNoSudo := &settings.Settings{Distro: plan.Debian.Name, Backend: engine.BackendVM, NoSudo: true}
	running, stopped := &engine.Machine{State: "running"}, &engine.Machine{State: "stopped"}
	failed := errors.New("docker does not answer")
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
		{"stopped, sudo off", deb, debNoSudo, false, stopped, nil, offerStart, nil}, // start applies it
		{"running, no settings before", nil, deb, false, running, nil, offerNone, nil},
		{"stopped, other linux", deb, fed, false, stopped, nil, offerStart, nil}, // start applies it
		{"stopped, same", deb, deb, false, stopped, nil, offerStart, nil},        // start applies it
		{"no machines here", nil, deb, true, nil, nil, offerNone, nil},
		{"no machines here, other linux", deb, fed, true, nil, failed, offerNone, nil},
		{"find fails, first setup", nil, deb, false, nil, failed, offerNone, nil},
		{"find fails, same", deb, deb, false, nil, failed, offerNone, nil},
		{"find fails, other linux", deb, fed, false, nil, failed, offerNone, failed},
		{"find fails, other backend", deb, dock, false, nil, failed, offerNone, failed},
		{"running, new sizes", deb, deb, false, runningSized, nil, offerRestart, nil},
		{"running, new sizes and nested", deb, deb, false, runningBoth, nil, offerNone, nil},
		{"running, new sizes, other linux", deb, fed, false, runningSized, nil, offerRecreate, nil},
		{"stopped, new sizes", deb, deb, false, stoppedSized, nil, offerStart, nil}, // start applies it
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

// vmOn is a running vm machine in network mode.
func vmOn(mode string) *engine.Machine {
	return &engine.Machine{Backend: engine.BackendVM, State: "running", Vsock: mode == engine.NetClosed,
		Labels: map[string]string{engine.SettingLabel("network"): mode}}
}

// netTo is the resize from internet to mode.
func netTo(mode string) resize {
	return resize{Network: mode, what: []string{"network internet → " + mode}}
}

// A running machine that differs must stop first; otherwise start is
// enough.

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
		// internet, all and filtered switch live; closed needs a restart.
		{"running, network", vmOn(engine.NetInternet), nil, netTo(engine.NetFiltered), start},
		{"running, network and sizes", vmOn(engine.NetInternet), nil, both, restart},
		{"running, network closed", vmOn(engine.NetInternet), nil, netTo(engine.NetClosed), restart},
	} {
		if got := appliesBy(c.m, c.why, c.rs, ""); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// settle resizes a stopped machine without asking; a refused resize goes
// to the replace question (an error without a terminal). A running
// machine is left alone.
func TestSettle(t *testing.T) {
	p := project.Scratch("toy")
	running, stopped := &engine.Machine{State: "running"}, &engine.Machine{State: "stopped"}
	rs := resize{CPUs: 64, what: []string{"cpus 2 → 64"}}
	refused := errors.New("cpus must be at most 16")
	const reason = "cpus 2 → 64 could not be applied in place (cpus must be at most 16)"
	// Declined: the next start asks again.
	const declined = "toy keeps its old sizes: " + reason + " (a new machine applies them: answer yes at the next vmchamp start -m toy)"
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
		// Results: replaced, the question's reasons (nil: not asked),
		// resizes tried, a warning substring ("": none).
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
		{name: "running, outdated", m: running, why: []string{"nested changed"}, wantWarn: "toy has updates (nested changed, cpus changed)"},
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

// The replace question names what survives: /work for a project, the
// home if persisted.
func TestReplaceLoss(t *testing.T) {
	persist := &engine.Machine{Labels: map[string]string{engine.SettingLabel("persist"): "true"}}
	bare := &engine.Machine{Labels: map[string]string{}}
	proj := &project.Project{Dir: "/x/app", Name: "app", User: "max"}
	scratch := &project.Project{Name: "tmp", User: "max"}
	for _, c := range []struct {
		p    *project.Project
		m    *engine.Machine
		want string
	}{
		{proj, persist, "/work and /home/max stay, everything else is rebuilt (Docker data too)"},
		{proj, bare, "/work stays, everything else is rebuilt (Docker data too)"},
		{scratch, persist, "/home/max stays, everything else is rebuilt (Docker data too)"},
		{scratch, bare, "Everything in it is rebuilt (Docker data too)"},
	} {
		if got := replaceLoss(c.p, c.m); got != c.want {
			t.Errorf("replaceLoss(%q, %v) = %q, want %q", c.p.Dir, c.m.Labels, got, c.want)
		}
	}
}

// A base with another timezone or locale must not replace the normal
// base's record; a rebuild of the same variant does.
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

// machineBase finds nothing without the engine label.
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
		{map[string]string{imageLabel: "d1"}, "", ""},
		{map[string]string{engineLabel: "docker:x", imageLabel: "p1"}, "docker:x", ""},
	} {
		e, b, ok := machineBase(&engine.Machine{Labels: c.labels}, ref)
		if e != c.eng || b.ID != c.id || ok != (c.id != "") {
			t.Errorf("%v: %q %+v %v", c.labels, e, b, ok)
		}
	}
}

// A machine with ssh stays without asking; one without is replaced if
// confirmed, else it is an error.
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

// A terminal to answer but none that redraws (TERM=dumb; ui.Live is
// false under go test): no form, so the first setup is the same error as
// without a terminal, and nothing is saved. There is no line mode.
func TestEnsureSettingsNoForm(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if ui.Live() {
		t.Skip("stdout redraws: the form would open")
	}
	fakeTerminal(t, true)
	p := &project.Project{Name: "app", Dir: t.TempDir(), User: "dev"}
	if _, err := ensureSettings(context.Background(), p); err == nil || !strings.Contains(err.Error(), "setup's form needs a terminal, or give settings") {
		t.Errorf("no form: %v", err)
	}
	path, _ := p.SettingsFile()
	if _, err := os.Stat(path); err == nil {
		t.Error("settings saved")
	}
}

// Without a terminal or settings start creates nothing (no silent
// defaults) and names setup; with settings it goes on.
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
	if err == nil || !strings.Contains(err.Error(), "app has no settings yet: setup's form needs a terminal, or give settings: vmchamp setup -m "+p.Dir+" KEY=VALUE…") {
		t.Errorf("project: %v", err)
	}
	path, _ := p.SettingsFile()
	if _, err := os.Stat(path); err == nil {
		t.Error("settings saved")
	}
	if _, err := ensureSettings(context.Background(), project.Scratch("tmp1")); err == nil || !strings.Contains(err.Error(), "vmchamp scratch -m tmp1") {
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

// Which network changes switch live and which wait for a restart (and
// why).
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

// Start's disk phases name the resize and build a missing vm disk first.
// Both fail at once here on purpose (bogus name and ID).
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

// The setup form's buttons follow the offer: Save and start (chosen
// first) where a start is offered, Save and restart (Save chosen first)
// where a restart is, Save alone otherwise.
func TestOfferButtons(t *testing.T) {
	labels := func(bs []ui.Button) (ls []string, first string) {
		for _, b := range bs {
			ls = append(ls, b.Label)
			if b.First {
				first = b.Label
			}
		}
		return ls, first
	}
	for _, c := range []struct {
		o       offer
		want    []string
		first   string
		choices []formChoice
	}{
		{offerStart, []string{"Save and start", "Save"}, "Save and start", []formChoice{choiceStart, choiceSave}},
		{offerRestart, []string{"Save and restart", "Save"}, "Save", []formChoice{choiceRestart, choiceSave}},
		{offerRecreate, []string{"Save"}, "", []formChoice{choiceSave}},
		{offerNone, []string{"Save"}, "", []formChoice{choiceSave}},
	} {
		bs, cs := offerButtons(c.o, "cpus 2 → 4")
		if ls, first := labels(bs); !slices.Equal(ls, c.want) || first != c.first || !slices.Equal(cs, c.choices) {
			t.Errorf("offer %d: %q (first %q), %v", c.o, ls, first, cs)
		}
	}
	if bs, _ := offerButtons(offerRestart, "cpus 2 → 4"); !strings.Contains(bs[0].Does, "cpus 2 → 4") {
		t.Errorf("restart does %q", bs[0].Does)
	}
}

// The first setup from start or scratch: its form's buttons are Save and
// start, which goes on with the settings, and Save, which ends start
// (errSavedOnly, exit 0); without the form (asked line by line) and on an
// error nothing ends it early.
func TestStartAfterSetup(t *testing.T) {
	o, what := firstSetupOffer(nil)
	bs, cs := offerButtons(o, what)
	if len(bs) != 2 || bs[0].Label != "Save and start" || !bs[0].First || bs[1].Label != "Save" {
		t.Fatalf("buttons %+v", bs)
	}
	s := &settings.Settings{Backend: engine.BackendContainer}
	for pressed, want := range []error{nil, errSavedOnly} {
		got, err := startAfterSetup(s, cs[pressed], nil)
		if !errors.Is(err, want) || (want == nil) != (got == s) {
			t.Errorf("%s: %v %v, want %v", bs[pressed].Label, got, err, want)
		}
	}
	if got, err := startAfterSetup(s, choiceAsk, nil); err != nil || got != s {
		t.Errorf("without the form: %v %v", got, err)
	}
	boom := errors.New("boom")
	if _, err := startAfterSetup(nil, choiceSave, boom); err != boom {
		t.Errorf("error: %v", err)
	}
}

// The form's button answers the start and restart setup offers: Save
// and start starts, Save does not, nothing is asked; without the form,
// and for a recreate, setup asks.
func TestAcceptOffer(t *testing.T) {
	for _, c := range []struct {
		o      offer
		c      formChoice
		answer bool
		want   bool
		asked  bool
	}{
		{offerStart, choiceStart, false, true, false},
		{offerStart, choiceSave, true, false, false},
		{offerRestart, choiceRestart, false, true, false},
		{offerRestart, choiceSave, true, false, false},
		{offerStart, choiceAsk, true, true, true},
		{offerStart, choiceAsk, false, false, true},
		{offerRestart, choiceAsk, true, true, true},
		{offerRecreate, choiceSave, true, true, true},
	} {
		asked := false
		ok, err := acceptOffer(c.o, c.c, func() (bool, error) { asked = true; return c.answer, nil })
		if ok != c.want || asked != c.asked || err != nil {
			t.Errorf("offer %d, choice %d: %v, asked %v, %v; want %v, asked %v", c.o, c.c, ok, asked, err, c.want, c.asked)
		}
	}
}
