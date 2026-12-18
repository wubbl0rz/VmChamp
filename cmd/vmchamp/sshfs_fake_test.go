package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// sshfsFake swaps the seams: mounts and unmounts change a fake
// mountinfo, nothing is run. busy: the first plain unmount fails busy.
type sshfsFake struct {
	info    map[string]string // mount point: type
	mounted [][]string        // the argvs of sshfs
	unmount [][]string        // the args of fusermount
	busy    bool
	failRun error
}

func fakeSSHFS(t *testing.T) *sshfsFake {
	t.Helper()
	f := &sshfsFake{info: map[string]string{}}
	old := []any{sshfsLookPath, sshfsMount, sshfsUnmount, sshfsMountInfo, sshfsOSRelease, sshfsHelp}
	t.Cleanup(func() {
		sshfsHelp = old[5].(func(string) string)
		clear(sshfsContains)
		sshfsLookPath = old[0].(func(string) (string, error))
		sshfsMount = old[1].(func([]string) error)
		sshfsUnmount = old[2].(func(string, ...string) (string, error))
		sshfsMountInfo = old[3].(func() (string, error))
		sshfsOSRelease = old[4].(func() string)
	})
	sshfsLookPath = func(b string) (string, error) { return "/usr/bin/" + b, nil }
	sshfsMount = func(argv []string) error {
		if f.failRun != nil {
			return f.failRun
		}
		f.mounted = append(f.mounted, argv)
		f.info[mountedDir(argv)] = sshfsType
		return nil
	}
	sshfsUnmount = func(bin string, args ...string) (string, error) {
		f.unmount = append(f.unmount, append([]string{bin}, args...))
		if f.busy && !slices.Contains(args, "-z") {
			return "fusermount3: failed to unmount /x: Device or resource busy\n", errors.New("exit status 1")
		}
		delete(f.info, args[len(args)-1])
		return "", nil
	}
	sshfsMountInfo = func() (string, error) {
		var b strings.Builder
		b.WriteString("22 1 8:1 / / rw - ext4 /dev/sda1 rw\n")
		for path, typ := range f.info {
			fmt.Fprintf(&b, "90 22 0:50 / %s rw - %s x rw\n", strings.ReplaceAll(path, " ", `\040`), typ)
		}
		return b.String(), nil
	}
	sshfsOSRelease = func() string { return "ID=fedora\n" }
	sshfsHelp = func(string) string { return "-o contain_symlinks\n" }
	clear(sshfsContains)
	return f
}

// sshfsEnv is a project dir, a cache dir and its machine's ssh entry.
func sshfsEnv(t *testing.T) (*project.Project, string, string) {
	t.Helper()
	if err := sshfsSupported(); err != nil {
		t.Skip(err)
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	pdir := filepath.Join(root, "proj")
	os.MkdirAll(pdir, 0o755)
	conf := filepath.Join(root, "p.conf")
	os.WriteFile(conf, []byte("Host p.vmchamp\n"), 0o600)
	return project.At(pdir), root, conf
}

var sshfsRunning = &engine.Machine{Name: "vmchamp-proj", State: "running"}

// mountedDir is the host dir of a mount command line: sshfs's third
// word, the last of vmchamp internal nfs-serve's (a Mac).
func mountedDir(argv []string) string {
	if len(argv) > 2 && argv[1] == "internal" {
		return argv[len(argv)-1]
	}
	return argv[2]
}
