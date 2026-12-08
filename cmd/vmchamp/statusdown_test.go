package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// status of a container machine whose recorded engine is down still
// shows the project block, the machine as unknown, and the engine's
// error; it exits 1 and writes nothing.
func TestStatusEngineDown(t *testing.T) {
	p := isolatedProject(t)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	sock := "unix://" + filepath.Join(t.TempDir(), "gone.sock")
	t.Setenv("DOCKER_HOST", sock)
	path, _ := p.SettingsFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	conf := "backend = \"container\"\nengine = \"docker\"\nengine_host = \"" + sock + "\"\ncpus = 1\nmemory = 512\n"
	if err := os.WriteFile(path, []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(p.Dir)
	before := treeOf(t, os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_DATA_HOME"))
	stdout, stderr, code := runMain(t, "status")
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	for _, want := range []string{p.Name + "  unknown · engine " + sock + " does not answer · container", "machine     container", "error: container engine: " + sock + " (the project's settings) does not answer"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("no %q in:\n%s\nstderr:\n%s", want, stdout, stderr)
		}
	}
	if after := treeOf(t, os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_DATA_HOME")); after != before {
		t.Errorf("status wrote:\nbefore %s\nafter %s", before, after)
	}
}

// unattended status with the machine's engine down still prints the
// JSON: the machine as unknown, an error naming the engine with a hint;
// it exits 1 and writes nothing.
func TestUnattendedStatusEngineDown(t *testing.T) {
	p := isolatedProject(t)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	sock := "unix://" + filepath.Join(t.TempDir(), "gone.sock")
	t.Setenv("DOCKER_HOST", sock)
	path, _ := p.SettingsFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	conf := "backend = \"container\"\nengine = \"docker\"\nengine_host = \"" + sock + "\"\ncpus = 1\nmemory = 512\n"
	if err := os.WriteFile(path, []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(p.Dir)
	before := treeOf(t, os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_DATA_HOME"))
	stdout, stderr, code := runMain(t, "unattended", "status")
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	var st unattendedState
	if err := json.Unmarshal([]byte(stdout), &st); err != nil {
		t.Fatalf("not JSON: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if st.Name != p.Name || st.State != "unknown" || st.Backend != "container" {
		t.Errorf("name %q state %q backend %q, want %q unknown docker", st.Name, st.State, st.Backend, p.Name)
	}
	if st.Error == nil {
		t.Fatalf("no error in:\n%s", stdout)
	}
	if st.Error.Engine != sock || !strings.Contains(st.Error.Message, sock+" (the project's settings) does not answer") || !strings.Contains(st.Error.Hint, "start it") {
		t.Errorf("error %+v", *st.Error)
	}
	if stderr != "" {
		t.Errorf("stderr: %s", stderr)
	}
	if after := treeOf(t, os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_DATA_HOME")); after != before {
		t.Errorf("unattended status wrote:\nbefore %s\nafter %s", before, after)
	}
}

// treeOf lists the files under dirs with their sizes.
func treeOf(t *testing.T, dirs ...string) string {
	t.Helper()
	var b strings.Builder
	for _, d := range dirs {
		filepath.Walk(d, func(p string, fi os.FileInfo, err error) error {
			if err == nil {
				fmt.Fprintf(&b, "%s %v %d %v\n", p, fi.Mode(), fi.Size(), fi.ModTime())
			}
			return nil
		})
	}
	return b.String()
}
