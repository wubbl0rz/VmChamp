package guest

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// userFeature is a user's feature as a machine gets it (Canonical).
const userFeature = `summary = 'ripgrep and fd'

[packages]
debian = ['ripgrep', 'fd-find']
default = ['ripgrep', 'fd']
`

// userFeatureFile is userFeature as a user writes it.
const userFeatureFile = `# ripgrep and fd
summary = "ripgrep and fd"

[packages]
default = ["ripgrep", "fd",]
debian = [
  "ripgrep",
  "fd-find", # fd's name there
]
`

func TestLoadUserFeatures(t *testing.T) {
	b, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "search.toml"), []byte(userFeatureFile), 0o644)
	os.WriteFile(filepath.Join(dir, "old.jsonc"), []byte(`{"summary": "x", "packages": {"debian": ["a"]}}`), 0o644) // not read
	os.WriteFile(filepath.Join(dir, "README"), []byte("not a feature"), 0o644)
	u, err := LoadUserFeatures(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	f := u["search"]
	if len(u) != 1 || f == nil || !f.User || f.Hash == "" || string(f.Raw()) != userFeature || f.Summary != "ripgrep and fd" {
		t.Fatalf("loaded %+v", u)
	}
	// Comments and layout do not count: the same hash as without.
	if g, err := ParseFeature("search", []byte(userFeature)); err != nil || g.Hash != f.Hash {
		t.Errorf("hash of the compact manifest %v, want %s: %v", g, f.Hash, err)
	}
	c := CatalogWith(b, u)
	if c["search"] != f || c["docker"] == nil || c["docker"].User {
		t.Errorf("catalog %v", c)
	}

	// A built-in's name, an unknown key, a bad package, too large: each
	// an error naming the file; the good one still loads.
	os.WriteFile(filepath.Join(dir, "docker.toml"), []byte(userFeature), 0o644)
	os.WriteFile(filepath.Join(dir, "bad.toml"), []byte("summary = \"x\"\npackages = { debian = [\"a;b\"] }\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "odd.toml"), []byte("summary = \"x\"\nvmOnly = true\npackages = { debian = [\"a\"] }\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "big.toml"), bytes.Repeat([]byte(" "), MaxUserFile+1), 0o644)
	os.WriteFile(filepath.Join(dir, "Upper.toml"), []byte(userFeature), 0o644)
	os.WriteFile(filepath.Join(dir, "line.toml"), []byte("summary = \"x\"\n\n[packages]\ndebian = 3\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "old.json"), []byte(userFeature), 0o644) // not a feature's file
	u, err = LoadUserFeatures(dir, b)
	if u["search"] == nil || len(u) != 1 {
		t.Errorf("good one: %v", u)
	}
	for _, want := range []string{"docker.toml: docker is a built-in feature", "bad.toml", `package "a;b"`, "odd.toml: feature odd: line 2: unknown key vmOnly", "big.toml: larger than 64 KiB", "Upper.toml", "line.toml: feature line: line 4:"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v, want %q", err, want)
		}
	}

	// No dir: none.
	if u, err := LoadUserFeatures(filepath.Join(dir, "none"), b); err != nil || len(u) != 0 {
		t.Errorf("no dir: %v %v", u, err)
	}
}

// A machine's catalog has the user's features vmchamp put there, and
// vmchamp-info lists them as the user's.
func TestCatalogUserFeatures(t *testing.T) {
	fakeRoot(t, map[string]string{
		UserFeaturesDir + "/search.toml": userFeature,
		"/etc/os-release":                "ID=debian\nVERSION_ID=\"13\"\n",
		"/usr/bin/apt-get":               "",
	})
	c, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	if c["search"] == nil || !c["search"].User || c["docker"] == nil {
		t.Fatalf("catalog %v", c)
	}
	avail, own := availableFeatures(map[string]AppliedFeature{"build": {}}, Machine{Kind: KindVM, Distro: "debian", CanKVM: true})
	if !slices.Contains(avail, "search") || !slices.Contains(avail, "docker") || !slices.Contains(avail, "vmchamp") ||
		slices.Contains(avail, "build") || !slices.Equal(own, []string{"search"}) {
		t.Errorf("available %v, own %v", avail, own)
	}
	// A container machine: not what can never be there (docker and
	// vmchamp are vm only), as setup checks it.
	avail, _ = availableFeatures(map[string]AppliedFeature{"build": {}}, Machine{Kind: KindContainer, Distro: "debian"})
	if slices.Contains(avail, "docker") || slices.Contains(avail, "vmchamp") || !slices.Contains(avail, "podman") || !slices.Contains(avail, "search") {
		t.Errorf("container: available %v", avail)
	}
	p, err := Resolve(c, []string{"search"}, debian13)
	if err != nil || strings.Join(p.Packages, " ") != "ripgrep fd-find" {
		t.Errorf("resolve: %v %v", p, err)
	}
}

// plan has its own copies (it cannot import guest).
func TestPlanPaths(t *testing.T) {
	if plan.UserFeaturesDir != UserFeaturesDir {
		t.Errorf("plan.UserFeaturesDir %s", plan.UserFeaturesDir)
	}
	li, err := plan.ParseLayerInfo("::vmchamp::layer os-release SUQ9eA==\n::vmchamp::layer applied e30=\n")
	if err != nil || li.OSRelease != "ID=x" {
		t.Errorf("%+v %v", li, err)
	}
	if !strings.Contains(plan.LayerScript("u", "vm", plan.FeatureSet{{Name: "a"}}), AppliedFile) {
		t.Error("plan's applied file is not guest.AppliedFile")
	}
}

func TestProbeSources(t *testing.T) {
	c := testCatalog(t)
	old := probeURL
	t.Cleanup(func() { probeURL = old })
	var asked []string
	probeURL = func(u string) error {
		asked = append(asked, u)
		return errNotPublished
	}
	got, err := ProbeSources(c, []string{"docker", "build"}, debian13)
	if err != nil || len(got) != 1 || !strings.HasPrefix(got["docker"], "Debian's docker.io") || len(asked) != 1 {
		t.Errorf("not published: %v %v %v", got, err, asked)
	}
	probeURL = func(string) error { return nil }
	if got, _ := ProbeSources(c, []string{"docker"}, debian13); got["docker"] != "docker-ce from download.docker.com" {
		t.Errorf("published: %v", got)
	}
	// What a machine recorded does not count: the host asks anew.
	fakeRoot(t, map[string]string{AppliedFile: `{"features": {"docker": {"hash": "` + c["docker"].Hash + `", "source": "Debian's docker.io (Docker has no packages for this release)"}}}`})
	if got, _ := ProbeSources(c, []string{"docker"}, debian13); got["docker"] != "docker-ce from download.docker.com" {
		t.Errorf("recorded: %v", got)
	}
}
