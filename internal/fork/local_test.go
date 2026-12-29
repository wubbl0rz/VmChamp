package fork

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// localPlace is a Place in root for a project with only a directory part.
func localPlace(root string) *Place {
	return &Place{Host: LocalHost, Dir: filepath.Join(root, "copy"), Settings: "x",
		SettingsFile: filepath.Join(root, "conf/p.toml"), HomeDir: filepath.Join(root, "homes/p"), GroupsFile: filepath.Join(root, "conf/groups"),
		FeaturesDir: filepath.Join(root, "conf/features"), Journals: filepath.Join(root, "fork")}
}

// Local copies whole or not at all: a refusal, a file that cannot be read and
// a ctx that ends are its errors, with nothing left.
func TestLocal(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a"), []byte(strings.Repeat("x", 1<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := func() *Manifest {
		return &Manifest{Name: "p", Dir: "x", Parts: []Part{{Name: PartDir, Bytes: 1 << 20, Files: 1}}}
	}
	run := func(ctx context.Context, root, tree string, progress func(int64)) (Reply, error) {
		return Local(ctx, manifest(), map[string]string{PartDir: tree}, "test", func(*Manifest) (*Place, error) { return localPlace(root), nil }, nil, progress)
	}
	nothing := func(what, root string) {
		t.Helper()
		ents, _ := os.ReadDir(root)
		for _, e := range ents {
			if e.Name() != "fork" {
				t.Errorf("%s: left %s", what, e.Name())
			}
		}
		if left, _ := os.ReadDir(filepath.Join(root, "fork")); len(left) > 0 {
			t.Errorf("%s: left the journal %v", what, left)
		}
	}

	root := t.TempDir()
	r, err := run(t.Context(), root, src, nil)
	if err != nil || r.Dir != filepath.Join(root, "copy") {
		t.Fatalf("%+v, %v", r, err)
	}
	if fi, err := os.Stat(filepath.Join(r.Dir, "a")); err != nil || fi.Size() != 1<<20 {
		t.Errorf("the copy: %v", err)
	}
	var re *RemoteError
	if _, err := run(t.Context(), root, src, nil); !errors.As(err, &re) || !strings.HasPrefix(re.Msg, "this host has ") {
		t.Errorf("again: %v", err)
	}

	root = t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	if _, err := run(ctx, root, src, func(int64) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	nothing("cancelled", root)

	if _, err := run(t.Context(), root, filepath.Join(src, "gone"), nil); err == nil || strings.Contains(err.Error(), "connection") {
		t.Errorf("no tree: %v", err)
	}
	nothing("no tree", root)

	// More than announced: the receive ends it while the source writes.
	big := t.TempDir()
	f, err := os.Create(filepath.Join(big, "a"))
	if err != nil {
		t.Fatal(err)
	}
	f.Truncate(100 << 20)
	f.Close()
	if _, err := run(t.Context(), root, big, nil); err == nil || !strings.Contains(err.Error(), "goes past the room") {
		t.Errorf("too much: %v", err)
	}
	nothing("too much", root)
}
