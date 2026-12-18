package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// fakeBuilder is a builder whose one item says why it builds.
func fakeBuilder(can bool) builder {
	return builder{name: "qemu builder", can: can, items: func(why string) []Item {
		return []Item{{Status: Info, Label: "qemu builder", Brief: "qemu builder (" + why + ")"}}
	}}
}

func TestBuilderItems(t *testing.T) {
	// No engine, no VMs: no machine at all, said in one line.
	if its := fakeBuilder(false).builds(false, "no container engine"); len(its) != 1 || its[0].Status != Fail || its[0].Label != "machines" ||
		!strings.Contains(its[0].Detail, "none can run here") || its[0].Hint != engine.NoMachinesHint {
		t.Errorf("no hypervisor: %+v", its)
	}
	if its := fakeBuilder(false).builds(true, "VMCHAMP_ENGINE=vm"); !strings.Contains(its[0].Hint, "unset VMCHAMP_ENGINE") {
		t.Errorf("VMCHAMP_ENGINE=vm, no hypervisor: %+v", its)
	}
	its := fakeBuilder(true).builds(false, "no container engine")
	if len(its) != 1 || its[0].Brief != "qemu builder (no container engine)" {
		t.Errorf("builds: %+v", its)
	}
}

func TestImageItems(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	day := int64(24 * 3600)
	imgs := []docker.APIImages{
		{RepoTags: []string{plan.LayerRepo + ":abc"}, Size: 1 << 30}, // a feature layer: not counted
		{ID: "a", RepoTags: []string{plan.BaseRepo + ":abc"}, Size: 512 << 20, Created: now.Unix() - 9*day},
		{ID: "d", RepoTags: []string{plan.BaseRepo + ":def"}, Size: 512 << 20, Created: now.Unix() - 1*day},
		{RepoTags: []string{"<none>:<none>"}, Size: 100 << 20},
		{Size: 100 << 20},
		{RepoTags: []string{"postgres:16"}, Size: 400 << 20},
	}
	own := baseIDs{current: map[string]bool{"a": true, "d": true}}
	its := imageItems(imgs, own, now)
	want := []struct {
		label, detail string
		status        Status
		hint          string
	}{
		{"base images", "2 (1.0 GiB) · oldest built 9d ago", Warn, "vmchamp self rebuild"},
		{"dangling images", "2 (200 MiB)", Info, "docker image prune · frees 200 MiB, of all untagged images, not only those of vmchamp"},
	}
	if len(its) != len(want) {
		t.Fatalf("got %+v", its)
	}
	for i, w := range want {
		it := its[i]
		if it.Label != w.label || it.Detail != w.detail || it.Status != w.status || !strings.HasPrefix(it.Hint, w.hint) {
			t.Errorf("got %+v, want %+v", it, w)
		}
	}
	// A fresh base, nothing dangling: just the count.
	if its := imageItems(imgs[2:3], own, now); len(its) != 1 || its[0].Status != Info || its[0].Hint != "" || its[0].Brief != "1 base image" {
		t.Errorf("fresh: %+v", its)
	}
	if its := imageItems(nil, own, now); len(its) != 0 {
		t.Errorf("none: %+v", its)
	}
	// Podman's names: localhost/ (built), docker.io/library/ (tagged).
	podman := []docker.APIImages{
		{ID: "a", RepoTags: []string{"localhost/" + plan.BaseRepo + ":abc"}, Created: now.Unix()},
		{ID: "d", RepoTags: []string{"docker.io/library/" + plan.BaseRepo + ":def"}, Created: now.Unix()},
		{RepoTags: []string{"docker.io/library/debian:stable-slim"}, Created: now.Unix()},
	}
	if its := imageItems(podman, own, now); len(its) != 1 || its[0].Brief != "2 base images" {
		t.Errorf("podman: %+v", its)
	}
}

// Right after vmchamp self rebuild the current bases are fresh: older ones
// (a machine still on one, an earlier build, another setup's) neither warn
// about their age nor count as this setup's current bases.
func TestImageItemsAfterRebuild(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the default setup: its bases carry no setup label
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("VMCHAMP_DIR", "")
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	day := int64(24 * 3600)
	imgs := []docker.APIImages{
		{ID: "new-vm", RepoTags: []string{plan.BaseRepo + ":vm"}, Size: 1 << 30, Created: now.Unix() - 60},
		{ID: "new-ct", RepoTags: []string{plan.BaseRepo + ":ct"}, Size: 1 << 30, Created: now.Unix() - 60},
		{ID: "old-used", RepoTags: []string{plan.BaseRepo + ":old1"}, Size: 1 << 30, Created: now.Unix() - 16*day},
		{ID: "old", RepoTags: []string{plan.BaseRepo + ":old2"}, Size: 1 << 30, Created: now.Unix() - 12*day},
		{ID: "other-setup", RepoTags: []string{plan.BaseRepo + ":other"}, Size: 1 << 30, Created: now.Unix() - 20*day, Labels: map[string]string{engine.SetupLabel: "setup-0123456789ab"}},
	}
	refs := map[string]engine.Base{
		"vmchamp-base:vm": {ID: "new-vm"}, "vmchamp-base:ct": {ID: "new-ct"},
		"vmchamp-base:gone": {ID: "old"}, // recorded, but no machine of this setup is of it
	}
	ms := []engine.Machine{
		{Labels: map[string]string{engine.BaseRefLabel: "vmchamp-base:vm", engine.BaseIDLabel: "old-used"}},
		{Labels: map[string]string{engine.BaseRefLabel: "vmchamp-base:ct", engine.BaseIDLabel: "new-ct"}},
	}
	its := imageItems(imgs, basesOf(refs, ms), now)
	if len(its) != 2 {
		t.Fatalf("got %+v", its)
	}
	if b := its[0]; b.Label != "base images" || b.Status != Info || b.Hint != "" || b.Brief != "2 base images" {
		t.Errorf("current: %+v", b)
	}
	if o := its[1]; o.Label != "older base images" || o.Status != Info || o.Brief != "3 older base images" ||
		o.Detail != "3 (3.0 GiB) · 1 with machines on them · of earlier builds or other setups" || !strings.HasPrefix(o.Hint, "vmchamp start") {
		t.Errorf("older: %+v", o)
	}
	// The same, 8 days later: now the current ones warn.
	if its := imageItems(imgs, basesOf(refs, ms), now.Add(8*24*time.Hour)); its[0].Status != Warn || its[0].Detail != "2 (2.0 GiB) · oldest built 8d ago" {
		t.Errorf("8 days later: %+v", its[0])
	}
	// No machine: nothing is current, nothing warns; self repair removes
	// old-used, neither recorded nor another setup's.
	if its := imageItems(imgs, basesOf(refs, nil), now); len(its) != 1 || its[0].Status != Info || its[0].Hint != "vmchamp self repair · removes 1 of this setup no machine uses" {
		t.Errorf("no machines: %+v", its)
	}
}

func TestStartHint(t *testing.T) {
	if engine.OnMac() {
		t.Skip("Linux start hints; engine.TestMacProduct covers the Mac")
	}
	for src, want := range map[string]string{
		"default socket":        startDocker,
		"$DOCKER_HOST":          "unset DOCKER_HOST",
		"docker context colima": "docker context use default",
	} {
		if h := startHint(engine.Endpoint{Host: "unix:///x", Source: src}); !strings.Contains(h, want) {
			t.Errorf("%s: %q", src, h)
		}
	}
}

// fakeSecurity is what fakeEngine's info says of its security options.
var fakeSecurity []string

// fakeEngine answers the few Docker API calls Engine makes.
func fakeEngine(t *testing.T, imgs []docker.APIImages) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/_ping"):
			w.Write([]byte("OK"))
		case strings.HasSuffix(p, "/version"):
			json.NewEncoder(w).Encode(map[string]any{"Version": "27.3.1", "ApiVersion": "1.47", "Components": []map[string]string{{"Name": "Engine", "Version": "27.3.1"}}})
		case strings.HasSuffix(p, "/info"):
			json.NewEncoder(w).Encode(map[string]any{"OSType": "linux", "SecurityOptions": fakeSecurity})
		case strings.HasSuffix(p, "/images/json"):
			json.NewEncoder(w).Encode(imgs)
		default:
			t.Errorf("unexpected %s %s", r.Method, p)
			http.Error(w, "no", http.StatusNotFound)
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			t.Errorf("not read-only: %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	return "tcp://" + strings.TrimPrefix(srv.URL, "http://")
}

func TestEngineHost(t *testing.T) {
	host := fakeEngine(t, []docker.APIImages{{Size: 1 << 20}})
	t.Setenv("DOCKER_HOST", host)
	s := Engine(&Env{Ctx: context.Background()})
	got := map[string]Item{}
	for _, it := range s.Items {
		got[it.Label] = it
	}
	if it := got["container engine"]; it.Status != OK || it.Brief != "docker 27.3.1 · $DOCKER_HOST" {
		t.Errorf("engine: %+v", it)
	}
	if it := got["dangling images"]; !strings.Contains(it.Hint, "docker image prune") {
		t.Errorf("dangling: %+v", it)
	}
	if it, ok := got["SELinux"]; ok {
		t.Errorf("SELinux without it: %+v", it)
	}
	// An engine on an SELinux host: machines run with label=disable.
	fakeSecurity = []string{"name=seccomp,profile=builtin", "name=selinux"}
	defer func() { fakeSecurity = nil }()
	t.Setenv("DOCKER_HOST", fakeEngine(t, nil))
	found := false
	for _, it := range Engine(&Env{Ctx: context.Background()}).Items {
		if it.Label == "SELinux" {
			found = true
			if it.Status != Warn || !strings.Contains(it.Detail, "label=disable") || !strings.Contains(it.Detail, "no SELinux confinement") || !strings.Contains(it.Hint, "vm") {
				t.Errorf("SELinux: %+v", it)
			}
		}
	}
	if !found {
		t.Error("no SELinux item")
	}
}

// An engine container machines cannot run on (rootless Docker here):
// status fails it for a container's project, warns without a project,
// and says nothing for a vm's (the engine only builds its base).
func TestEngineRefused(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	fakeSecurity = []string{"name=seccomp,profile=builtin", "name=rootless"}
	defer func() { fakeSecurity = nil }()
	t.Setenv("DOCKER_HOST", fakeEngine(t, nil))
	item := func(backend string) (Item, bool) {
		for _, it := range Engine(&Env{Ctx: context.Background(), Backend: backend}).Items {
			if it.Label == "container machines" {
				return it, true
			}
		}
		return Item{}, false
	}
	if it, ok := item(engine.BackendContainer); !ok || it.Status != Fail || !strings.Contains(it.Detail, "rootless Docker is not supported") {
		t.Errorf("docker: %+v %v", it, ok)
	}
	if it, ok := item(""); !ok || it.Status != Warn {
		t.Errorf("no project: %+v %v", it, ok)
	}
	if it, ok := item(engine.BackendVM); ok {
		t.Errorf("vm: %+v", it)
	}
}

// The vm backend: the host's engine builds, the QEMU builder makes the
// disks; for a container's project the builder only verbose.
func TestEngineVM(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir()) // not the host's running builder
	t.Setenv("DOCKER_HOST", fakeEngine(t, nil))
	labels := func(s Section) string {
		var l []string
		for _, it := range s.Items {
			l = append(l, it.Label)
		}
		return strings.Join(l, ", ")
	}
	s := Engine(&Env{Ctx: context.Background(), Backend: engine.BackendVM})
	if got := labels(s); got != "container engine, "+builderLabel+", builder data disk, vm base disks" {
		t.Errorf("vm: %s", got)
	}
	if b := s.Items[1].Brief; b != "(none yet)" {
		t.Errorf("vm: %q", b)
	}
	s = Engine(&Env{Ctx: context.Background()})
	if got := labels(s); got != "container engine, "+builderLabel+", builder data disk, vm base disks" {
		t.Errorf("no project: %s", got)
	}
	s = Engine(&Env{Ctx: context.Background(), Backend: engine.BackendContainer})
	// Rootful (the fake): root in the machine is root on /work, but on a
	// Mac, whose engines' VM gives root's files to the host user.
	rootful := ", rootful engine"
	if runtime.GOOS == "darwin" {
		rootful = ""
	}
	if got := labels(s); got != "container engine"+rootful {
		t.Errorf("docker: %s", got)
	}
	s = Engine(&Env{Ctx: context.Background(), Backend: engine.BackendContainer, Verbose: true})
	if got := labels(s); got != "container engine"+rootful+", "+builderLabel+", builder data disk, vm base disks" {
		t.Errorf("docker verbose: %s", got)
	}
}

func TestEngineUnreachable(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("DOCKER_HOST", "tcp://"+addr)
	start := time.Now()
	s := Engine(&Env{Ctx: context.Background(), Backend: engine.BackendContainer})
	it := s.Items[len(s.Items)-1]
	if it.Status != Fail || !strings.Contains(it.Detail, "does not answer (connection refused)") || it.Hint == "" || time.Since(start) > engineTimeout+time.Second {
		t.Errorf("got %+v after %v", it, time.Since(start))
	}

	t.Setenv("DOCKER_HOST", "ssh://me@box")
	s = Engine(&Env{Backend: engine.BackendContainer})
	if it := s.Items[len(s.Items)-1]; it.Status != Warn || !strings.Contains(it.Detail, "not supported") {
		t.Errorf("ssh: %+v", it)
	}

	t.Setenv("VMCHAMP_ENGINE", "vm")
	s = Engine(&Env{})
	if it := s.Items[0]; !strings.Contains(it.Brief+it.Detail, "VMCHAMP_ENGINE=vm") {
		t.Errorf("vm: %+v", s.Items)
	}
}

func TestUnusableItems(t *testing.T) {
	if engine.OnMac() {
		t.Skip("Linux hints and the qemu builder; engine.TestMac* cover the Mac")
	}
	deny := errors.New(`Get "http://unix.sock/_ping": dial unix /var/run/docker.sock: connect: permission denied`)
	refused := docker.ErrConnectionRefused
	def := engine.Endpoint{Host: "unix:///var/run/docker.sock", Source: "default socket"}
	dh := engine.Endpoint{Host: "unix:///var/run/docker.sock", Source: "$DOCKER_HOST"}
	// As engine.NewClient wraps the ping error.
	wrap := func(ep engine.Endpoint, err error) error {
		if ep.Source == "default socket" {
			return fmt.Errorf("%w: engine %s (%s) does not answer: %w", engine.ErrDefaultEngineDown, ep.Host, ep.Source, err)
		}
		return fmt.Errorf("engine %s (%s) does not answer: %w", ep.Host, ep.Source, err)
	}
	for _, c := range []struct {
		name    string
		ep      engine.Endpoint
		err     error
		backend string
		canVM   bool
		status  Status
		detail  string // in the engine item's Detail
		hint    string // in its Hint
		builder bool   // a builder VM item follows
	}{
		{"default, denied, vm", def, deny, "vm", true, Warn, "(default socket) not usable (permission denied); builds use the qemu builder", "usermod -aG docker", true},
		{"default, denied, no project", def, deny, "", true, Warn, "not usable (permission denied)", "sg docker", true},
		{"default, denied, container backend", def, deny, "container", true, Fail, "does not answer (permission denied)", "usermod -aG docker", false},
		{"DOCKER_HOST, denied", dh, deny, "vm", true, Fail, "($DOCKER_HOST) does not answer (permission denied)", "usermod -aG docker", false},
		{"default, refused, vm", def, refused, "vm", true, Warn, "not usable (connection refused)", startDocker, true},
		{"default, denied, no kvm", def, deny, "vm", false, Fail, "does not answer (permission denied)", "usermod -aG docker", false},
		{"default, refused, no kvm", def, refused, "", false, Fail, "does not answer (connection refused)", startDocker, false},
	} {
		its, built := unusableItems(c.ep, wrap(c.ep, c.err), c.backend, fakeBuilder(c.canVM))
		it := its[0]
		if it.Status != c.status || it.Label != "container engine" || !strings.Contains(it.Detail, c.detail) || !strings.Contains(it.Hint, c.hint) {
			t.Errorf("%s: %+v", c.name, it)
		}
		ok := len(its) == 2 && its[1].Brief == "qemu builder (host engine not usable)"
		if ok != c.builder || built != c.builder || len(its) > 2 {
			t.Errorf("%s: builder items %+v", c.name, its[1:])
		}
	}
}

// qbuilderItems: the image, whether it runs, old images, the data disk
// and the base disks, all Info.
func TestQBuilderItems(t *testing.T) {
	briefs := func(is []Item) string {
		var b []string
		for _, it := range is {
			if it.Status != Info {
				t.Errorf("not Info: %+v", it)
			}
			if it.Brief != "" {
				b = append(b, it.Brief)
			}
		}
		return strings.Join(b, ", ")
	}
	if got := briefs(qbuilderItems(engine.QBuilderInfo{Rev: "abc"}, nil, 0, 0, "")); got != "(none yet), no data disk yet, no base disks" {
		t.Errorf("none: %q", got)
	}
	i := engine.QBuilderInfo{Rev: "abc", Cached: true, Running: true, RunningRev: "abc", DataSize: 64 << 30, DataUsed: 3 << 30}
	if got := briefs(qbuilderItems(i, nil, 2, 1<<30, "")); got != "running, data 3.0 GiB of 64.0 GiB, 2 base disks (1.0 GiB)" {
		t.Errorf("running: %q", got)
	}
	if got := qbuilderItems(i, nil, 0, 0, "host engine not usable")[0].Brief; got != "running · builds: host engine not usable" {
		t.Errorf("builds: %q", got)
	}
	// Another cache's builder runs: running, not "not made yet running".
	other := engine.QBuilderInfo{Rev: "abc", Running: true, RunningRev: "abc"}
	if got := qbuilderItems(other, nil, 0, 0, "host engine not usable")[0].Brief; got != "running · builds: host engine not usable" {
		t.Errorf("running, other cache: %q", got)
	}
	other.RunningRev = "old"
	if got := qbuilderItems(other, nil, 0, 0, "")[0].Brief; got != "not made yet, running old, outdated · abc" {
		t.Errorf("outdated, other cache: %q", got)
	}
	i.Cached = false
	i.Running = false
	if got := qbuilderItems(i, nil, 0, 0, "")[0].Brief; got != "(none yet)" {
		t.Errorf("not made: %q", got)
	}
	i.Cached = true
	if got := qbuilderItems(i, nil, 0, 0, "")[0].Brief; got != "stopped" {
		t.Errorf("stopped: %q", got)
	}
	i.Running = true
	i.RunningRev, i.Old, i.OldBytes = "old", 1, 600<<20
	is := qbuilderItems(i, nil, 1, 0, "")
	if !strings.Contains(is[0].Brief, "running old, outdated") || is[1].Label != "old builder images" || is[1].Hint == "" {
		t.Errorf("outdated, old images: %+v", is)
	}
	if is := qbuilderItems(engine.QBuilderInfo{}, errors.New("no HOME"), 0, 0, ""); len(is) != 1 || is[0].Status != Warn {
		t.Errorf("error: %+v", is)
	}
}

// A container project hears that root in its machine is root on /work
// and the home (a warning), and that machines run without AppArmor (a
// hint); a vm project nothing of it.
func TestHostNoteItems(t *testing.T) {
	items := hostNoteItems(engine.BackendContainer, "no apparmor", "root is root")
	if len(items) != 2 || items[0].Status != Info || items[0].Label != "AppArmor" || items[1].Status != Warn ||
		items[1].Detail != "root is root" || !strings.Contains(items[1].Hint, "sudo no") {
		t.Errorf("docker: %+v", items)
	}
	if items := hostNoteItems(engine.BackendVM, "no apparmor", "root is root"); items != nil {
		t.Errorf("vm: %+v", items)
	}
	if items := hostNoteItems("", "", "root is root"); len(items) != 0 {
		t.Errorf("no project: %+v", items)
	}
	if items := hostNoteItems(engine.BackendContainer, "", ""); len(items) != 0 {
		t.Errorf("rootless: %+v", items)
	}
}

// Installed but stopped engines: an item each, "not running" with no start
// command, but not again the host engine that its own item reports down.
func TestStoppedItems(t *testing.T) {
	usable := engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///var/run/docker.sock", Kind: engine.KindDocker}, Version: "docker 29.1.0"}
	podman := engine.Candidate{Endpoint: engine.Endpoint{Kind: engine.KindPodman}, Missing: "not running", Hint: "podman is not running"}
	docker := engine.Candidate{Endpoint: engine.Endpoint{Kind: engine.KindDocker}, Missing: "not running", Hint: "docker is not running"}
	colima := engine.Candidate{Endpoint: engine.Endpoint{Kind: engine.KindDocker}, Missing: "not running", Label: "Colima"}
	absent := engine.Candidate{Endpoint: engine.Endpoint{Kind: engine.KindPodman}, Missing: "not installed"}
	describe := func(its []Item) string {
		var s []string
		for _, it := range its {
			if it.Status != Info || it.Hint != "" || it.Detail != it.Brief {
				t.Errorf("item: %+v", it)
			}
			s = append(s, it.Label+" "+it.Brief)
		}
		return strings.Join(s, " · ")
	}
	for i, c := range []struct {
		cs   []engine.Candidate
		down string
		want string
	}{
		{[]engine.Candidate{usable, podman}, "", "podman not running"},
		{[]engine.Candidate{usable, absent}, "", ""},
		{[]engine.Candidate{docker, podman}, engine.KindDocker, "podman not running"},
		{[]engine.Candidate{docker, colima, absent}, engine.KindDocker, "Colima not running"},
	} {
		if got := describe(stoppedItems(c.cs, c.down)); got != c.want {
			t.Errorf("%d: %q, want %q", i, got, c.want)
		}
	}

	// In the engine section, after the engine's own items.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DOCKER_HOST", fakeEngine(t, nil))
	old := engineChoices
	engineChoices = func(context.Context) []engine.Candidate { return []engine.Candidate{usable, podman} }
	t.Cleanup(func() { engineChoices = old })
	s := Engine(&Env{Ctx: context.Background(), Backend: engine.BackendContainer})
	if got := describe(s.Items[len(s.Items)-1:]); got != "podman not running" {
		t.Errorf("section: %q", got)
	}
}
