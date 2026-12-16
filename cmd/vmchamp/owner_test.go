package main

import (
	"os"
	"testing"
)

// The desktop socket dir must be the user's on every host (macOS too):
// root's / is not, a dir of the test's is.
func TestOwnedByUser(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root owns /")
	}
	fi, err := os.Lstat("/")
	if err != nil {
		t.Fatal(err)
	}
	if ownedByUser(fi) == nil {
		t.Error("/ taken as the user's")
	}
	fi, err = os.Lstat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := ownedByUser(fi); err != nil {
		t.Errorf("own dir: %v", err)
	}
}
