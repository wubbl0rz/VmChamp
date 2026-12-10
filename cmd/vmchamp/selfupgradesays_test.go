package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/upgrade"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// upgradeTestKey is internal/upgrade's test public key (testdata/test.pub),
// which signed testdata/SHA256SUMS as vmchamp 1.4.2.
const upgradeTestKey = "U0xe4MUR+Qt/4I8n4eVOHTLJaBwb4/7WErzeyelDhj4Zb6k00XAYqfua"

// fakeRelease serves internal/upgrade's signed test release (1.4.2, its
// linux-amd64 binary is "amd64 binary\n") and makes self upgrade treat a new
// executable as this vmchamp at version own (dev: a development build). It
// returns that executable.
func fakeRelease(t *testing.T, own string, dev bool) string {
	t.Helper()
	files := map[string][]byte{"vmchamp-linux-amd64": []byte("amd64 binary\n")}
	for _, f := range []string{upgrade.SumsName, upgrade.SigName} {
		b, err := os.ReadFile(filepath.Join("..", "..", "internal", "upgrade", "testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		files[f] = b
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	t.Setenv(upgrade.URLEnv, srv.URL)
	exe := filepath.Join(t.TempDir(), "vmchamp")
	if err := os.WriteFile(exe, []byte("old binary\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ownV, _ := version.Parse(own)
	k, a, o, d, n, x := upgradeKey, upgradeAsset, upgradeOwn, upgradeDev, upgradeNewer, upgradeExePath
	t.Cleanup(func() {
		upgradeKey, upgradeAsset, upgradeOwn, upgradeDev, upgradeNewer, upgradeExePath = k, a, o, d, n, x
	})
	upgradeKey = func() (upgrade.PublicKey, error) { return upgrade.ParsePublicKey(upgradeTestKey) }
	upgradeAsset = func() string { return "vmchamp-linux-amd64" }
	upgradeOwn = func() string { return own }
	upgradeDev = func() bool { return dev }
	upgradeNewer = func(r version.V) bool { return dev || version.Compare(r, ownV) > 0 }
	upgradeExePath = func() (string, error) { return exe, nil }
	return exe
}

// self upgrade reports a newer release, refuses an older one or one without
// this host's binary, and installs a newer one.
func TestSelfUpgradeSays(t *testing.T) {
	ctx := context.Background()
	run := func(args ...string) (string, error) {
		return plainOut(t, func() error { return selfUpgrade(ctx, args) })
	}

	fakeRelease(t, "1.4.2", false)
	out, err := run()
	if err != nil || !strings.Contains(out, "vmchamp 1.4.2 is up to date: the newest release") {
		t.Errorf("same release: %v\n%s", err, out)
	}

	fakeRelease(t, "1.5.0", false)
	_, err = run()
	if want := "is vmchamp 1.4.2, older than this 1.5.0: no downgrade"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("older release: %v, want %q", err, want)
	}

	exe := fakeRelease(t, "1.4.1", false)
	out, err = run("--check")
	if err != nil || !strings.Contains(out, "vmchamp 1.4.2 is out, this is 1.4.1") || !strings.Contains(out, "vmchamp self upgrade installs it") {
		t.Errorf("--check: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old binary\n" {
		t.Errorf("--check installed %q", b)
	}

	fakeRelease(t, "dev-3516242ab12c", true)
	out, err = run("--check")
	if want := "vmchamp 1.4.2 is out, this is a development build (dev-3516242ab12c), not a release"; err != nil || !strings.Contains(out, want) {
		t.Errorf("--check of a development build: %v\n%s", err, out)
	}

	fakeRelease(t, "1.4.1", false)
	upgradeAsset = func() string { return "vmchamp-plan9-amd64" }
	_, err = run()
	if want := "vmchamp 1.4.2 has no vmchamp-plan9-amd64 in its SHA256SUMS: none for " + runtime.GOOS + "/" + runtime.GOARCH; err == nil || err.Error() != want {
		t.Errorf("no binary: %v, want %q", err, want)
	}

	exe = fakeRelease(t, "1.4.1", false)
	out, err = run()
	if err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	real, _ := filepath.EvalSymlinks(exe)
	for _, want := range []string{"upgraded vmchamp 1.4.1 → 1.4.2", real,
		"machines get the new vmchamp at their next start; a start says if one needs a new machine"} {
		if !strings.Contains(out, want) {
			t.Errorf("upgrade: no %q in:\n%s", want, out)
		}
	}
	if b, _ := os.ReadFile(exe); string(b) != "amd64 binary\n" {
		t.Errorf("installed %q", b)
	}
}

// A vmchamp that apt or dnf installed is refused before anything is
// fetched, naming the command that updates it; --check says it too.
func TestSelfUpgradePackaged(t *testing.T) {
	ctx := context.Background()
	old := upgradeOwner
	t.Cleanup(func() { upgradeOwner = old })
	for _, o := range []upgrade.Owner{
		{Manager: "apt", Package: "vmchamp", Update: "sudo apt update && sudo apt install vmchamp"},
		{Manager: "dnf", Package: "vmchamp", Update: "sudo dnf upgrade --refresh vmchamp"},
	} {
		exe := fakeRelease(t, "1.4.1", false)
		real, _ := filepath.EvalSymlinks(exe)
		var asked []string
		upgradeOwner = func(_ context.Context, paths ...string) *upgrade.Owner {
			asked = paths
			return &o
		}
		t.Setenv(upgrade.URLEnv, "http://127.0.0.1:1") // nothing may be fetched
		_, err := plainOut(t, func() error { return selfUpgrade(ctx, nil) })
		want := real + " is installed by " + o.Manager + " (package vmchamp): update it with " + o.Update
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", o.Manager, err, want)
		}
		if len(asked) != 2 || asked[0] != exe || asked[1] != real {
			t.Errorf("%s: asked for %q", o.Manager, asked)
		}
		if b, _ := os.ReadFile(exe); string(b) != "old binary\n" {
			t.Errorf("%s: replaced by %q", o.Manager, b)
		}
		fakeRelease(t, "1.4.1", false)
		out, err := plainOut(t, func() error { return selfUpgrade(ctx, []string{"--check"}) })
		if err != nil || !strings.Contains(out, "vmchamp 1.4.2 is out, this is 1.4.1") || !strings.Contains(out, "update it with "+o.Update) {
			t.Errorf("%s --check: %v\n%s", o.Manager, err, out)
		}
	}
}
