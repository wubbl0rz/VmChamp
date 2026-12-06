package engine

import (
	"os"
	"strconv"
	"testing"
)

// orphanOf: only a build container (BuildLabel) of this host and user
// whose run is gone; never a machine, an image's empty label, another
// host's or user's, nor (in a test run) another run's.
func TestOrphanOf(t *testing.T) {
	t.Setenv(TestRunEnv, "")
	alive := map[int]bool{100: true}
	old := processAlive
	t.Cleanup(func() { processAlive = old })
	processAlive = func(pid int) bool { return alive[pid] }
	const host, uid = "box", 1000
	own := func(pid int) map[string]string {
		return map[string]string{BuildLabel: host + "/" + strconv.Itoa(uid) + "/" + strconv.Itoa(pid)}
	}
	for _, c := range []struct {
		name   string
		labels map[string]string
		want   bool
	}{
		{"gone", own(200), true},
		{"running build", own(100), false},
		{"this run", own(os.Getpid()), false},
		{"image's empty label", map[string]string{BuildLabel: ""}, false},
		{"no label", map[string]string{}, false},
		{"machine", func() map[string]string { l := own(200); l[DockerLabel] = "x"; return l }(), false},
		{"other host", map[string]string{BuildLabel: "other/1000/200"}, false},
		{"other user", map[string]string{BuildLabel: "box/1001/200"}, false},
		{"garbage", map[string]string{BuildLabel: "box/x/200"}, false},
		{"no pid", map[string]string{BuildLabel: "box/1000/0"}, false},
	} {
		if _, got := orphanOf(c.labels, host, uid); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// In a test run: only that run's.
	t.Setenv(TestRunEnv, "r1")
	if _, ok := orphanOf(own(200), host, uid); ok {
		t.Error("test run: one without the run's label")
	}
	l := own(200)
	l[TestRunLabel] = "r2"
	if _, ok := orphanOf(l, host, uid); ok {
		t.Error("test run: another run's")
	}
	l[TestRunLabel] = "r1"
	if pid, ok := orphanOf(l, host, uid); !ok || pid != 200 {
		t.Errorf("test run: its own: %d %v", pid, ok)
	}
}

func TestBuildOwner(t *testing.T) {
	h, u, p, ok := parseBuildOwner(buildOwner())
	if host, _ := os.Hostname(); !ok || h != host || u != os.Getuid() || p != os.Getpid() {
		t.Errorf("%q %d %d %v", h, u, p, ok)
	}
}
