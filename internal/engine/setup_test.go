package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// asSetup makes this run the setup with VMCHAMP_DIR root ("": the
// default one) in a home of the test's, and returns its SetupValue.
func asSetup(t *testing.T, home, root string) string {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv(project.DirEnv, root)
	if root == "" {
		for _, x := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
			t.Setenv(x, "")
		}
	}
	return SetupValue()
}

func TestSetupValue(t *testing.T) {
	home := t.TempDir()
	if v := asSetup(t, home, ""); v != "" {
		t.Errorf("the default setup's value %q, want none", v)
	}
	a := asSetup(t, home, filepath.Join(home, "a"))
	b := asSetup(t, home, filepath.Join(home, "b"))
	if len(a) != len("setup-")+12 || !strings.HasPrefix(a, "setup-") || a == b {
		t.Errorf("setups a and b: %q, %q, want two setup-<12 hex>", a, b)
	}
	// The same long form as the setup's AuthDir (authSub).
	if sub, err := authSub(); err != nil || sub != b {
		t.Errorf("authSub %q (%v), SetupValue %q", sub, err, b)
	}
	// XDG_CONFIG_HOME alone is a setup of its own too.
	asSetup(t, home, "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "x"))
	if v := SetupValue(); v == "" || v == a || v == b {
		t.Errorf("a setup by XDG_CONFIG_HOME: %q", v)
	}

	asSetup(t, home, filepath.Join(home, "a"))
	for _, c := range []struct {
		labels map[string]string
		own    bool
	}{
		{map[string]string{SetupLabel: a}, true},
		{map[string]string{SetupLabel: b}, false},
		{map[string]string{}, false}, // the default setup's
		{nil, false},
	} {
		if got := OwnSetup(c.labels); got != c.own {
			t.Errorf("as a: OwnSetup(%v) = %v", c.labels, got)
		}
	}
	// MarkSetup: this run's value, whatever the caller put there.
	l := map[string]string{SetupLabel: b}
	if MarkSetup(l); l[SetupLabel] != a {
		t.Errorf("MarkSetup as a: %v", l)
	}
	asSetup(t, home, "")
	if MarkSetup(l); len(l) != 0 {
		t.Errorf("MarkSetup as the default setup: %v, want no label", l)
	}
	if !OwnSetup(nil) || OwnSetup(map[string]string{SetupLabel: a}) {
		t.Error("as the default setup: unlabelled machines are its own, a's are not")
	}
}

// A new machine of either backend carries its setup's label, and the
// default setup's none (nothing changes for it).
func TestNewMachineSetupLabel(t *testing.T) {
	home := t.TempDir()
	k := engineKind{seccomp: "{}", boot: "vmchamp-boot-x"}
	labelsOf := func() (ctr, vm map[string]string) {
		o := testUp()
		o.Image = "vmchamp-base:abc"
		o.Labels[SetupLabel] = "setup-000000000000" // never the caller's
		c, err := dockerConfig(o, k)
		if err != nil {
			t.Fatal(err)
		}
		return c.Config.Labels, vmLabels(o)
	}
	asSetup(t, home, "")
	ctr, vm := labelsOf()
	if _, ok := ctr[SetupLabel]; ok {
		t.Errorf("the default setup's container has %s=%q", SetupLabel, ctr[SetupLabel])
	}
	if _, ok := vm[SetupLabel]; ok {
		t.Errorf("the default setup's vm has %s=%q", SetupLabel, vm[SetupLabel])
	}
	a := asSetup(t, home, filepath.Join(home, "a"))
	if ctr, vm = labelsOf(); ctr[SetupLabel] != a || vm[SetupLabel] != a {
		t.Errorf("setup a's machines: container %q, vm %q, want %q", ctr[SetupLabel], vm[SetupLabel], a)
	}
}

// setupEngine is a fake engine with one login machine per setup: the
// default one's (no label), a's and b's. It does not filter by label
// itself, as if the engine ignored the filter; filters gets each list
// request's.
func setupEngine(t *testing.T, a, b string, filters *[]string) {
	t.Helper()
	type ctr struct{ name, setup string }
	cs := []ctr{{"vmchamp-auth", ""}, {"vmchamp-" + strings.TrimPrefix(a, "setup-") + "-auth", a}, {"vmchamp-" + strings.TrimPrefix(b, "setup-") + "-auth", b}}
	labels := func(c ctr) string {
		l := `"vmchamp.machine":"true","vmchamp.scratch":"true","vmchamp.network":"internet"`
		if c.setup != "" {
			l += fmt.Sprintf(`,%q:%q`, SetupLabel, c.setup)
		}
		return "{" + l + "}"
	}
	useDocker(t, engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case engineMeta(w, r, `{"Version":"27.0"}`, `{"ID":"eng-1","Name":"h"}`):
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			q, _ := url.QueryUnescape(r.URL.RawQuery)
			*filters = append(*filters, q)
			var out []string
			for _, c := range cs {
				out = append(out, fmt.Sprintf(`{"Id":"x","Names":["/%s"],"Image":"img","State":"running","Labels":%s}`, c.name, labels(c)))
			}
			io.WriteString(w, "["+strings.Join(out, ",")+"]")
		default:
			for _, c := range cs {
				if c.name == inspected(r) {
					fmt.Fprintf(w, `{"Id":"x","Name":"/%s","State":{"Status":"running","Running":true},"Config":{"Image":"img","Labels":%s}}`, c.name, labels(c))
					return
				}
			}
			noSuchContainer(w)
		}
	}))
}

// One engine, three setups, each with a login machine auth: every setup
// lists and finds only its own (security: without this a second setup
// started, logged in to and removed the first one's login machine).
func TestContainerMachinesOfOwnSetupOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv(TestUserRunEnv, t.TempDir())
	a := asSetup(t, home, filepath.Join(home, "a"))
	b := asSetup(t, home, filepath.Join(home, "b"))
	var filters []string
	setupEngine(t, a, b, &filters)
	ctx := context.Background()
	names := func(ms []Machine) []string {
		var out []string
		for _, m := range ms {
			out = append(out, m.Name)
		}
		slices.Sort(out)
		return out
	}
	nameOf := func(v string) string { return "vmchamp-" + strings.TrimPrefix(v, "setup-") + "-auth" }
	for _, c := range []struct {
		what, root string
		own        string
		others     []string
	}{
		{"the default setup", "", "vmchamp-auth", []string{nameOf(a), nameOf(b)}},
		{"setup a", filepath.Join(home, "a"), nameOf(a), []string{"vmchamp-auth", nameOf(b)}},
		{"setup b", filepath.Join(home, "b"), nameOf(b), []string{"vmchamp-auth", nameOf(a)}},
	} {
		v := asSetup(t, home, c.root)
		if c.root == "" {
			t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
		}
		filters = nil
		ms, err := DockerMachines(WithEndpoint(ctx, Endpoint{Host: "unix:///fake"}))
		if err != nil || !slices.Equal(names(ms), []string{c.own}) {
			t.Errorf("%s lists %v (%v), want only %s", c.what, names(ms), err, c.own)
		}
		// The engine is asked for the setup's only, where it can be.
		if v != "" && (len(filters) == 0 || !strings.Contains(filters[0], SetupLabel+"="+v)) {
			t.Errorf("%s: list filters %q, want %s=%s", c.what, filters, SetupLabel, v)
		}
		if p := (&project.Project{Name: "auth"}).VM(); p != c.own {
			t.Errorf("%s: the machine auth is named %s, want %s", c.what, p, c.own)
		}
		if m, err := (DockerBackend{}).VM(ctx, io.Discard, c.own); err != nil || m == nil || !m.Running() {
			t.Errorf("%s does not find its own %s: %+v %v", c.what, c.own, m, err)
		}
		cli, _ := dockerClient(ctx)
		for _, o := range c.others {
			if m, err := (DockerBackend{}).VM(ctx, io.Discard, o); err != nil || m != nil {
				t.Errorf("%s finds another setup's %s: %+v %v", c.what, o, m, err)
			}
			// ssh-stdio's way in (ContainerSSH) inspects by name.
			ins, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: o, Context: ctx})
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := inspectedMachine(ins, o); ok {
				t.Errorf("%s: ssh reaches another setup's %s", c.what, o)
			}
		}
	}
}

// vm machines of another setup in the same cache dir (two setups that
// differ in XDG_CONFIG_HOME only) are not listed.
func TestVMMachinesOfOwnSetupOnly(t *testing.T) {
	home := t.TempDir()
	asSetup(t, home, "")
	vmHome(t)
	save := func() string {
		o := testUp()
		o.Name = (&project.Project{Name: "web"}).VM()
		s, err := newVMState(o)
		if err != nil {
			t.Fatal(err)
		}
		dir, _ := vmDir(s.Name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := s.save(dir); err != nil {
			t.Fatal(err)
		}
		return s.Name
	}
	def := save()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "x"))
	own := save()
	if def != "vmchamp-web" || own == def || !strings.HasSuffix(own, "-web") {
		t.Fatalf("machine names: default %s, the other setup's %s", def, own)
	}
	list := func() []string {
		ms, err := VMMachines(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range ms {
			out = append(out, m.Name)
		}
		return out
	}
	if got := list(); !slices.Equal(got, []string{own}) {
		t.Errorf("the other setup lists %v, want only %s", got, own)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	if got := list(); !slices.Equal(got, []string{def}) {
		t.Errorf("the default setup lists %v, want only %s", got, def)
	}
}
