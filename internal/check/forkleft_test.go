package check

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// What a fork's receive that was killed left (its journal names its
// temp dirs, no receive holds it) is a leftover, for rm --leftovers
// and self status; the user's own dir a journal names is not.
func TestLeftoversBrokenFork(t *testing.T) {
	h := t.TempDir()
	in := leftoverInput{forks: filepath.Join(h, "data", "fork"), home: h}
	tmp := filepath.Join(h, "src", ".vmchamp-fork-app-0123456789ab")
	os.MkdirAll(tmp, 0o700)
	os.MkdirAll(in.forks, 0o700)
	journal := filepath.Join(in.forks, "0123456789ab.pending")
	os.WriteFile(journal, []byte(tmp+"\n"+filepath.Join(h, "src")+"\n"), 0o600)
	ls := leftovers(context.Background(), in)
	if len(ls) != 1 || ls[0].Kind != "broken-off fork" || !slices.Equal(ls[0].Paths, []string{tmp, journal}) ||
		!strings.Contains(ls[0].Detail, "~/src/.vmchamp-fork-app-0123456789ab") {
		t.Fatalf("leftovers %+v", ls)
	}
	if items := leftoverItems(ls); len(items) != 1 || !strings.Contains(items[0].Detail, "1 broken-off fork") || !strings.Contains(items[0].Hint, "vmchamp rm --leftovers") {
		t.Errorf("items %+v", items)
	}
}
