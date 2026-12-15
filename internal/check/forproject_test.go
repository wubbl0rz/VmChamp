package check

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// ForProject: only problems, and only the project's: the engine of a
// container machine that does not answer, the machine's own netd; no
// Info (verbose: a hint), nothing of other machines.
func TestForProject(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("VMCHAMP_ENGINE", "")
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "gone.sock"))
	dir := t.TempDir()
	p := &project.Project{Name: "app", Dir: dir}
	other := engine.Machine{Name: (&project.Project{Name: "other"}).VM(), Backend: engine.BackendContainer, State: "running", NetdDown: true,
		Labels: map[string]string{engine.ProjectLabel: "/gone"}}
	m := &engine.Machine{Name: p.VM(), Backend: engine.BackendContainer, State: "stopped", NetdDown: true,
		Labels: map[string]string{engine.ProjectLabel: dir}}
	e := &Env{Ctx: context.Background(), Project: p, Backend: engine.BackendContainer, Machine: m, Machines: []engine.Machine{other}}
	s := ForProject(e)
	var labels []string
	for _, it := range s.Items {
		labels = append(labels, it.Label)
		if it.Status != Warn && it.Status != Fail {
			t.Errorf("not a problem: %+v", it)
		}
		if strings.Contains(it.Label, "other") || strings.Contains(it.Detail, "other") {
			t.Errorf("another machine: %+v", it)
		}
	}
	got := strings.Join(labels, ",")
	if !strings.Contains(got, "container engine") || !strings.Contains(got, ",app") {
		t.Errorf("items %s: want the engine that does not answer and the machine's netd\n%+v", got, s.Items)
	}
	for _, it := range s.Items {
		if it.Label == "container engine" && (it.Status != Fail || !strings.Contains(it.Detail, "does not answer")) {
			t.Errorf("engine: %+v", it)
		}
	}

	// No project: nothing.
	if s := ForProject(&Env{}); len(s.Items) != 0 {
		t.Errorf("without a project: %+v", s.Items)
	}
}
