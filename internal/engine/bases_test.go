package engine

import (
	"os"
	"path/filepath"
	"testing"

	docker "github.com/fsouza/go-dockerclient"
)

// The same ref built by two engines is two records: a build on one
// neither overwrites the other's nor drops its other refs; the newest of
// them is the one of the latest build.
func TestBasesPerEngine(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const (
		ref    = "vmchamp-base:abc"
		docker = "docker:76130a4b"
		podman = "podman:host:/home/max/.local/share/containers/storage"
		owner  = "max:1000/debian"
	)
	set := func(e, ref string, b Base, replace bool) {
		t.Helper()
		if err := SetBase(e, ref, b, replace); err != nil {
			t.Fatal(err)
		}
	}
	set(docker, ref, Base{ID: "d1", Built: "2026-11-01T00:00:00Z", Owner: owner}, true)
	set(podman, "vmchamp-base:old", Base{ID: "p0", Owner: owner}, false)
	set(podman, ref, Base{ID: "p1", Built: "2026-11-02T00:00:00Z", Owner: owner}, true)

	if b, ok := LookupBase(docker, ref); !ok || b.ID != "d1" {
		t.Errorf("docker's record: %+v %v", b, ok)
	}
	if b, ok := LookupBase(podman, ref); !ok || b.ID != "p1" {
		t.Errorf("podman's record: %+v %v", b, ok)
	}
	if _, ok := LookupBase(podman, "vmchamp-base:old"); ok {
		t.Error("podman's build kept its older ref of the owner")
	}
	if e, b, ok := NewestBase(ref); !ok || e != podman || b.ID != "p1" {
		t.Errorf("newest: %s %+v %v", e, b, ok)
	}
	if _, _, ok := NewestBase("vmchamp-base:none"); ok {
		t.Error("newest of a ref without a record")
	}

	// docker builds it anew: podman's records of the owner stay.
	set(podman, "vmchamp-base:other", Base{ID: "p2", Owner: owner}, false)
	set(docker, ref, Base{ID: "d2", Built: "2026-11-03T00:00:00Z", Owner: owner}, true)
	if _, ok := LookupBase(podman, "vmchamp-base:other"); !ok {
		t.Error("docker's build dropped podman's record")
	}
	if e, b, _ := NewestBase(ref); e != docker || b.ID != "d2" {
		t.Errorf("newest after the rebuild: %s %+v", e, b)
	}
	if of := BasesOf(ref); len(of) != 2 || of[docker].ID != "d2" || of[podman].ID != "p1" {
		t.Errorf("BasesOf: %+v", of)
	}
}

// A record of an older vmchamp (by ref only) is ignored, and the next
// SetBase writes it anew.
func TestBasesOldRecord(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path, err := basesFile()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	old := `{"vmchamp-base:abc": {"id": "sha256:1", "built": "2026-11-01T00:00:00Z", "owner": "max/debian"}}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if bases, err := Bases(); err != nil || len(bases) != 0 {
		t.Errorf("old record read as %+v, %v", bases, err)
	}
	if err := SetBase("docker:76130a4b", "vmchamp-base:abc", Base{ID: "sha256:2"}, false); err != nil {
		t.Fatal(err)
	}
	if b, ok := LookupBase("docker:76130a4b", "vmchamp-base:abc"); !ok || b.ID != "sha256:2" {
		t.Errorf("after SetBase: %+v %v", b, ok)
	}
}

// One daemon is one engine, whatever socket it is reached by: Docker by
// its ID, Podman (a new ID at every /info) by its host and image store.
func TestEngineIdentity(t *testing.T) {
	for _, c := range []struct {
		info   docker.DockerInfo
		podman bool
		want   string
	}{
		{docker.DockerInfo{ID: "76130a4b", Name: "h", DockerRootDir: "/var/lib/docker"}, false, "docker:76130a4b"},
		{docker.DockerInfo{ID: "0d4a5d4e", Name: "h", DockerRootDir: "/var/tmp/p/root"}, true, "podman:h:/var/tmp/p/root"},
		{docker.DockerInfo{Name: "h", DockerRootDir: "/var/lib/docker"}, false, "docker:h:/var/lib/docker"},
	} {
		if got := engineIdentity(&c.info, c.podman); got != c.want {
			t.Errorf("%+v podman=%v: %q, want %q", c.info, c.podman, got, c.want)
		}
		if !engineKey(c.want) {
			t.Errorf("engineKey(%q) = false", c.want)
		}
	}
	if engineKey("unix:///run/docker.sock") {
		t.Error("an endpoint taken for an engine ID")
	}
}

// Records an older vmchamp keyed by the socket path go: no machine names
// that engine any more.
func TestBasesEndpointKeys(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path, err := basesFile()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	old := `{"unix:///run/docker.sock": {"vmchamp-base:abc": {"id": "sha256:1", "disk": "d1"}},
		"docker:76130a4b": {"vmchamp-base:abc": {"id": "sha256:2"}}}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	bases, err := Bases()
	if err != nil || len(bases) != 1 || bases["docker:76130a4b"]["vmchamp-base:abc"].ID != "sha256:2" {
		t.Errorf("read as %+v, %v", bases, err)
	}
}

func TestBases(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const e = "docker:76130a4b"
	if _, ok := LookupBase(e, "a"); ok {
		t.Fatal("found a base in an empty record")
	}
	for ref, b := range map[string]Base{
		"a": {ID: "1", Owner: "max/debian", Disk: "d1"},
		"b": {ID: "2", Owner: "max/debian"},
		"c": {ID: "3", Owner: "max/fedora"},
	} {
		if err := SetBase(e, ref, b, false); err != nil {
			t.Fatal(err)
		}
	}
	if b, ok := LookupBase(e, "a"); !ok || b.ID != "1" || b.Disk != "d1" {
		t.Errorf("a: %+v %v", b, ok)
	}
	if _, ok := LookupBase("docker:other", "a"); ok {
		t.Error("a found on another engine")
	}
	// Beside the base disks.
	path, err := basesFile()
	if err != nil {
		t.Fatal(err)
	}
	if dir, err := VMBasesDir(); err != nil || filepath.Dir(path) != filepath.Dir(dir) {
		t.Errorf("bases file %s, disks %s (%v)", path, dir, err)
	}

	// A new debian base of max replaces a and b, not fedora's c.
	if err := SetBase(e, "d", Base{ID: "4", Owner: "max/debian"}, true); err != nil {
		t.Fatal(err)
	}
	bases, err := Bases()
	if err != nil {
		t.Fatal(err)
	}
	if got := bases[e]; len(bases) != 1 || len(got) != 2 || got["c"].ID != "3" || got["d"].ID != "4" {
		t.Errorf("after replace: %+v", bases)
	}
}
