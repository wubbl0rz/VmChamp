package check

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// leftoverFixture is a host with files of five projects:
//   - gone: its directory is gone, with home, settings, build log and ssh config
//   - idle: no machine, its directory is there
//   - live: has a machine
//   - cur: the current project, no machine
//   - lost: no machine, no settings: directory unknown
//
// and an ssh config of nothing. Each project also has a <key>.image,
// which is not vmchamp's and so no leftover.
func leftoverFixture(t *testing.T) (leftoverInput, map[string]*project.Project) {
	t.Helper()
	h := t.TempDir()
	in := leftoverInput{
		cache:    filepath.Join(h, "cache", "projects"),
		settings: filepath.Join(h, "config", "projects"),
		homes:    filepath.Join(h, "data", "home"),
		ssh:      filepath.Join(h, "ssh"),
	}
	ps := map[string]*project.Project{}
	for _, name := range []string{"gone", "idle", "live", "cur", "lost"} {
		dir := filepath.Join(h, "src", name)
		if name != "gone" {
			os.MkdirAll(dir, 0o755)
		}
		p := &project.Project{Name: name, Dir: dir}
		ps[name] = p
		k := p.Key()
		if name != "lost" {
			s := &settings.Settings{CPUs: 2, MemMiB: 2048}
			writeSized(t, filepath.Join(in.settings, k+".toml"), 0)
			os.WriteFile(filepath.Join(in.settings, k+".toml"), s.Format(dir), 0o644)
		}
		writeSized(t, filepath.Join(in.cache, k+".build.log"), 10)
		writeSized(t, filepath.Join(in.cache, k+".image"), 10)
		writeSized(t, filepath.Join(in.ssh, name+".conf"), 10)
	}
	writeSized(t, filepath.Join(in.homes, ps["gone"].Key(), "f"), 4096)
	writeSized(t, filepath.Join(in.cache, ps["lost"].Key()+".bridge.log"), 10)
	writeSized(t, filepath.Join(in.ssh, "nobody.conf"), 10)
	writeSized(t, filepath.Join(in.ssh, "id_ed25519"), 10)
	writeSized(t, filepath.Join(in.cache, "unrelated.txt"), 10)
	in.machines = []engine.Machine{
		{Name: "vmchamp-live", Labels: map[string]string{engine.ProjectLabel: ps["live"].Dir}},
	}
	in.current = ps["cur"]
	return in, ps
}

func TestLeftovers(t *testing.T) {
	in, ps := leftoverFixture(t)
	items := leftovers(context.Background(), in)
	got := map[string]Leftover{}
	for _, it := range items {
		got[it.Label] = it
	}
	for _, l := range []string{"idle", "live", "cur", "ssh config idle", "ssh config live", "ssh config cur", "ssh config gone", "ssh config id_ed25519"} {
		if _, ok := got[l]; ok {
			t.Errorf("%s reported: %+v", l, got[l])
		}
	}
	gone := got["gone"]
	if gone.Status != Warn || !strings.Contains(gone.Detail, "project gone ("+ps["gone"].Dir+")") {
		t.Errorf("gone: %+v", gone)
	}
	for _, want := range []string{"home", "settings", "build log", "ssh config"} {
		if !strings.Contains(gone.Detail, want) {
			t.Errorf("gone: no %s in %q", want, gone.Detail)
		}
	}
	if strings.Contains(gone.Detail, "image") || strings.Contains(gone.Hint, ".image") {
		t.Errorf("gone: a .image taken: %+v", gone)
	}
	k := ps["gone"].Key()
	home := filepath.Join(in.homes, k)
	for _, want := range []string{
		"chmod -R u+w " + home + " && rm -rf " + home,
		filepath.Join(in.settings, k+".toml"),
		filepath.Join(in.cache, k+".build.log"),
		filepath.Join(in.ssh, "gone.conf"),
	} {
		if !strings.Contains(gone.Hint, want) {
			t.Errorf("gone hint: no %q in %q", want, gone.Hint)
		}
	}
	lost := got["lost"]
	// lost has neither machine nor settings: gone too, with its ssh config.
	if lost.Status != Warn || !strings.Contains(lost.Detail, "no machine, no settings") || !strings.Contains(lost.Detail, "ssh config") ||
		!strings.Contains(lost.Hint, filepath.Join(in.cache, ps["lost"].Key()+".bridge.log")) {
		t.Errorf("lost: %+v", lost)
	}
	if n := got["ssh config nobody"]; n.Status != Info || n.Hint != "rm "+filepath.Join(in.ssh, "nobody.conf") {
		t.Errorf("nobody: %+v", n)
	}
	if len(items) != 3 {
		t.Errorf("%d items: %+v", len(items), items)
	}

	// What rm --leftovers deletes: all of gone and of lost.
	if len(gone.Paths) != 4 || !slices.Contains(gone.Paths, home) || !slices.Contains(gone.Paths, filepath.Join(in.ssh, "gone.conf")) {
		t.Errorf("gone paths %q", gone.Paths)
	}
	if len(lost.Paths) != 3 || !slices.Contains(lost.Paths, filepath.Join(in.ssh, "lost.conf")) {
		t.Errorf("lost paths %q", lost.Paths)
	}
	// Gone projects for move --relink (gone has its settings) and rm
	// --leftovers, the ssh config for self repair.
	sum := leftoverItems(items)
	if len(sum) != 2 || sum[0].Status != Warn || sum[0].Hint != "vmchamp move --relink · takes one over in the current directory; vmchamp rm --leftovers removes them" ||
		sum[0].Detail != "2 gone projects (gone, lost)" ||
		sum[1].Status != Info || !strings.HasPrefix(sum[1].Hint, "vmchamp self repair") || sum[1].Detail != "1 ssh config" {
		t.Errorf("summed up: %+v", sum)
	}
	// Only lost (no settings: nothing names its directory): rm
	// --leftovers alone.
	if sum := leftoverItems([]Leftover{lost}); len(sum) != 1 || !strings.HasPrefix(sum[0].Hint, "vmchamp rm --leftovers · ") {
		t.Errorf("lost summed up: %+v", sum)
	}
}

// A scratch machine without one (settings, network rules): no leftover
// for status; for rm --all it goes, and so does idle (directory there,
// no machine). A .sh beside the settings (an older vmchamp's project
// script) is no file of vmchamp's: never one to remove.
func TestLeftoversAll(t *testing.T) {
	in, ps := leftoverFixture(t)
	s := project.Scratch("tmp")
	writeSized(t, filepath.Join(in.settings, s.Key()+".toml"), 10)
	writeSized(t, filepath.Join(in.settings, s.Key()+".sh"), 10)
	writeSized(t, filepath.Join(in.settings, s.Key()+".rules"), 10)
	idleScript := filepath.Join(in.settings, ps["idle"].Key()+".sh")
	writeSized(t, idleScript, 10)
	idleAllow := filepath.Join(in.settings, ps["idle"].Key()+".rules")
	writeSized(t, idleAllow, 10)
	for _, l := range leftovers(context.Background(), in) {
		if l.Label == "tmp" || l.Label == "idle" {
			t.Errorf("status reports %+v", l)
		}
	}
	in.all = true
	got := map[string]Leftover{}
	for _, l := range leftovers(context.Background(), in) {
		got[l.Label] = l
	}
	if l := got["tmp"]; l.Kind != "scratch" || slices.Contains(l.Paths, filepath.Join(in.settings, s.Key()+".sh")) ||
		!slices.Contains(l.Paths, filepath.Join(in.settings, s.Key()+".rules")) || !strings.Contains(l.Detail, "network rules") {
		t.Errorf("scratch: %+v", l)
	}
	if l := got["idle"]; l.Kind != "idle project" || slices.Contains(l.Paths, idleScript) || !slices.Contains(l.Paths, idleAllow) ||
		!slices.Contains(l.Paths, filepath.Join(in.settings, ps["idle"].Key()+".toml")) || !slices.Contains(l.Paths, filepath.Join(in.ssh, "idle.conf")) {
		t.Errorf("idle: %+v", l)
	}
	if _, ok := got["live"]; ok {
		t.Errorf("live (has a machine) is in: %+v", got["live"])
	}
}

// rm keeps a home (when told to) but not the settings: that home is no leftover.
func TestLeftoversKeptHome(t *testing.T) {
	in, ps := leftoverFixture(t)
	lostHome := filepath.Join(in.homes, ps["lost"].Key())
	writeSized(t, filepath.Join(lostHome, "f"), 10)
	cleaned := (&project.Project{Name: "cleaned", Dir: "/src/cleaned"}).Key()
	writeSized(t, filepath.Join(in.homes, cleaned, "f"), 10)
	for _, l := range leftovers(context.Background(), in) {
		if l.Label == "cleaned" {
			t.Errorf("only a kept home, reported: %+v", l)
		}
		if l.Label == "lost" && (slices.Contains(l.Paths, lostHome) || strings.Contains(l.Detail, "home")) {
			t.Errorf("lost with its kept home: %+v", l)
		}
	}
}

func TestLeftoversMachinesUnknown(t *testing.T) {
	in, _ := leftoverFixture(t)
	in.machines, in.merr = nil, errors.New("listing timed out")
	items := leftovers(context.Background(), in)
	// Only what is gone for sure; live is not taken for gone without its
	// machine.
	var labels []string
	for _, it := range items {
		labels = append(labels, it.Label)
	}
	if strings.Join(labels, ",") != "gone" {
		t.Errorf("labels %q", labels)
	}
	if strings.Contains(items[0].Detail, "ssh config") {
		t.Errorf("ssh config without the machines: %+v", items[0])
	}
}

func TestLeftoversNone(t *testing.T) {
	fakeXDG(t)
	sec := Leftovers(&Env{Ctx: context.Background()})
	if len(sec.Items) != 0 {
		t.Errorf("%+v", sec.Items)
	}
}

func TestSettingsDir(t *testing.T) {
	p := &project.Project{Name: "app", Dir: "/src/app"}
	k := leftoverFiles{key: p.Key(), name: "app"}
	path := filepath.Join(t.TempDir(), "s.toml")
	for content, want := range map[string]string{
		string((&settings.Settings{CPUs: 1, MemMiB: 1}).Format(p.Dir)):    "/src/app",
		string((&settings.Settings{CPUs: 1, MemMiB: 1}).Format("/other")): "", // not k's key
		"cpus = 1\n": "",
		"# vmchamp setup for relative; change it with: vmchamp setup\n": "",
	} {
		os.WriteFile(path, []byte(content), 0o644)
		if got := settingsDir(path, k); got != want {
			t.Errorf("settingsDir(%q) = %q, want %q", content, got, want)
		}
	}
}

func TestLeftoversTilde(t *testing.T) {
	in, ps := leftoverFixture(t)
	in.home = filepath.Dir(filepath.Dir(in.cache)) // the fixture's root
	k := ps["gone"].Key()
	for _, it := range leftovers(context.Background(), in) {
		if it.Label == "gone" && !strings.HasPrefix(it.Hint, "chmod -R u+w ~/data/home/"+k+" && rm -rf ~/data/home/"+k+" ~/config/") {
			t.Errorf("hint %q", it.Hint)
		}
	}
}

func TestHintPath(t *testing.T) {
	for _, c := range [][3]string{
		{"/h", "/h/.ssh/vmchamp/app.conf", "~/.ssh/vmchamp/app.conf"},
		{"/h", "/h/My Files/x", "'/h/My Files/x'"}, // ~ does not expand in quotes
		{"/h", "/elsewhere/x", "/elsewhere/x"},
		{"", "/h/x", "/h/x"},
	} {
		if got := hintPath(c[0], c[1]); got != c[2] {
			t.Errorf("hintPath(%q, %q) = %s, want %s", c[0], c[1], got, c[2])
		}
	}
}
