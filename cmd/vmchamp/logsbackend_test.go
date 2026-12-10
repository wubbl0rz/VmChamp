package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// logs goes by the existing machine's backend, the saved one only without a
// machine: after setup changed the backend, --console still works for a vm
// still there and is refused for a container still there.
func TestLogsMachineBackend(t *testing.T) {
	for _, c := range []struct {
		saved, machine string // machine "": none
		wantErr        bool
	}{
		{engine.BackendContainer, engine.BackendVM, false},
		{engine.BackendVM, engine.BackendContainer, true},
		{engine.BackendContainer, "", true},
		{engine.BackendVM, "", false},
	} {
		t.Run(c.saved+"-"+c.machine, func(t *testing.T) {
			p := isolatedProject(t)
			path, _ := p.SettingsFile()
			os.MkdirAll(filepath.Dir(path), 0o755)
			if err := os.WriteFile(path, []byte("backend = \""+c.saved+"\"\ncpus = 1\nmemory = 512\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			old := logsMachine
			t.Cleanup(func() { logsMachine = old })
			logsMachine = func(context.Context, *project.Project, io.Writer) (*engine.Machine, error) {
				if c.machine == "" {
					return nil, nil
				}
				return &engine.Machine{Name: p.VM(), Backend: c.machine}, nil
			}
			stdout := os.Stdout
			devnull, _ := os.Open(os.DevNull)
			os.Stdout = devnull
			err := logs(context.Background(), []string{"--console", "--path", "-m", p.Dir})
			os.Stdout = stdout
			devnull.Close()
			if (err != nil) != c.wantErr {
				t.Errorf("saved %s, machine %q: err %v, want error %v", c.saved, c.machine, err, c.wantErr)
			}
		})
	}
}
