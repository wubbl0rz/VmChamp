package main

import (
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// The template is short and works as it is: it reads as a feature
// with an entry for every family and something to install, and only
// its summary is still to write. Its commented-out keys read too.
func TestFeatureTemplate(t *testing.T) {
	b, err := guest.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	tpl := featureTemplate("tools")
	warns, err := checkFeature("tools", []byte(tpl), b)
	if err != nil {
		t.Fatalf("the template: %v", err)
	}
	if !slices.Equal(warns, []string{"no summary yet: setup and vmchamp features show it"}) {
		t.Errorf("warnings %q", warns)
	}
	f, err := guest.ParseFeature("tools", []byte(tpl))
	if err != nil {
		t.Fatal(err)
	}
	for _, fam := range guest.Families {
		if len(f.Packages[fam.Name]) == 0 && fam.Name != "ubuntu" {
			t.Errorf("no packages for %s", fam.Name)
		}
	}
	if n := strings.Count(tpl, "\n"); n > 25 {
		t.Errorf("the template has %d lines, at most 25", n)
	}
	for _, k := range []string{"vmchamp help features", "vmchamp features test tools"} {
		if !strings.Contains(tpl, k) {
			t.Errorf("the template does not name %s", k)
		}
	}
	if strings.Contains(tpl, "NAME") {
		t.Error("NAME left in the template")
	}
	// The commented-out keys (after "# Optional:", to the blank line),
	// uncommented, read too.
	var on []string
	optional := false
	for l := range strings.Lines(tpl) {
		switch {
		case strings.HasPrefix(l, "# Optional:"):
			optional = true
		case strings.TrimSpace(l) == "":
			optional = false
		case optional:
			l = strings.TrimPrefix(l, "# ")
		}
		on = append(on, l)
	}
	full, err := guest.ParseFeature("tools", []byte(strings.Join(on, "")))
	if err != nil {
		t.Fatalf("the template, uncommented: %v", err)
	}
	if full.Script["default"] == "" || len(full.Services) != 1 {
		t.Errorf("uncommented: %+v", full)
	}
}

// vmchamp help features documents every key of the format, as the
// template points there.
func TestFeatureKeysDocumented(t *testing.T) {
	var full strings.Builder
	for _, s := range helpSections("features") {
		full.WriteString(s.body + "\n")
	}
	page := full.String()
	var keys []string
	var walk func(reflect.Type)
	walk = func(rt reflect.Type) {
		for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Map {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct {
			return
		}
		for i := range rt.NumField() {
			sf := rt.Field(i)
			name, _, _ := strings.Cut(sf.Tag.Get("toml"), ",")
			if name == "" || name == "-" {
				continue
			}
			keys = append(keys, name)
			walk(sf.Type)
		}
	}
	walk(reflect.TypeFor[guest.Feature]())
	slices.Sort(keys)
	keys = slices.Compact(keys)
	if len(keys) < 25 {
		t.Fatalf("only the keys %q", keys)
	}
	for _, k := range keys {
		if !strings.Contains(page, `"`+k+`"`) {
			t.Errorf("vmchamp help features does not document \"%s\"", k)
		}
	}
}

func TestCheckFeature(t *testing.T) {
	b, err := guest.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	warns, err := checkFeature("rg", []byte(`summary = "ripgrep"
groups = ["video"]

[packages]
debian = ["ripgrep"]
arch = ["ripgrep"]
`), b)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(warns, "\n")
	for _, want := range []string{"no entry for fedora (fedora fedora-rawhide)", "no entry for rhel (alma10 alma9 alma8)", "sudo=false"} {
		if !strings.Contains(got, want) {
			t.Errorf("warnings %q, want %q", got, want)
		}
	}
	if strings.Contains(got, "for debian") || strings.Contains(got, "for ubuntu") || strings.Contains(got, "for arch") {
		t.Errorf("warnings %q: debian covers ubuntu, arch is there", got)
	}
	for in, want := range map[string]string{
		"summary = \"x\"\n\n[pakages]\ndefault = []\n":                  "line 3: unknown key pakages",
		"summary = \"x\"\n\n[packages]\ndefault = [\"a\"\n":             "line 4:",
		"summary = \"x\"\nsummary = \"y\"\npackages = { default = [] }": "line 2:",
		`{"summary": "x", "packages": {"default": ["a"]}}`:              "line 1:",
	} {
		if _, err := checkFeature("x", []byte(in), b); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
	if _, err := checkFeature("docker", []byte("summary = \"x\"\npackages = { default = [\"a\"] }\n"), b); err == nil {
		t.Error("a built-in's name")
	}
}

// new, edit and rm of the user's features in a config dir of its own;
// the editor a script.
func TestFeaturesNewEditRm(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	editor := filepath.Join(t.TempDir(), "ed")
	// It writes a feature with a comment, a trailing comma.
	os.WriteFile(editor, []byte("#!/bin/sh\nprintf '# mine\\nsummary = \"jq\"\\npackages = { default = [\"jq\",] }\\n' > \"$1\"\n"), 0o755)
	t.Setenv("VISUAL", editor)
	b, _ := guest.Builtin()
	dir := filepath.Join(cfg, "vmchamp", "features")
	ctx := t.Context()
	if err := newFeature(ctx, dir, "jq", "", b); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "jq.toml")); !strings.HasPrefix(string(got), "# mine") {
		t.Errorf("jq.toml %q", got)
	}
	if err := newFeature(ctx, dir, "jq", "", b); err == nil || !strings.Contains(err.Error(), "features edit jq") {
		t.Errorf("new again: %v", err)
	}
	if err := newFeature(ctx, dir, "docker", "", b); err == nil || !strings.Contains(err.Error(), "built-in") {
		t.Errorf("new docker: %v", err)
	}
	if err := editFeature(ctx, dir, "build", b); err == nil || !strings.Contains(err.Error(), "cannot be edited") {
		t.Errorf("edit build: %v", err)
	}
	if err := editFeature(ctx, dir, "nope", b); err == nil || !strings.Contains(err.Error(), "features new nope") {
		t.Errorf("edit nope: %v", err)
	}
	if err := editFeature(ctx, dir, "jq", b); err != nil {
		t.Errorf("edit jq: %v", err)
	}
	// A broken one, without a terminal: an error, the file stays.
	os.WriteFile(editor, []byte("#!/bin/sh\nprintf 'summary = \"jq\"\\npkgs = {}\\n' > \"$1\"\n"), 0o755)
	if err := editFeature(ctx, dir, "jq", b); err == nil || !strings.Contains(err.Error(), "fail to start") {
		t.Errorf("edit jq broken: %v", err)
	}
	if err := rmFeature(ctx, dir, "build", b); err == nil || !strings.Contains(err.Error(), "cannot be removed") {
		t.Errorf("rm build: %v", err)
	}
	if err := rmFeature(ctx, dir, "nope", b); err == nil {
		t.Error("rm nope")
	}

	// Which projects have it: their saved settings.
	projects := filepath.Join(cfg, "vmchamp", "projects")
	os.MkdirAll(projects, 0o755)
	os.WriteFile(filepath.Join(projects, "a-1234.conf"), []byte("# vmchamp setup for /src/a; change it with vmchamp setup\nfeatures=build jq\n"), 0o644)
	os.WriteFile(filepath.Join(projects, "b-1234.conf"), []byte("# vmchamp setup for /src/b; change it with vmchamp setup\nfeatures=build\n"), 0o644)
	os.WriteFile(filepath.Join(projects, "t-1234.conf"), []byte("# vmchamp setup for the scratch machine t; change it with vmchamp setup\nname=t\nfeatures=jq\n"), 0o644)
	if got := featureUsers("jq"); !slices.Equal(got, []string{"/src/a", "scratch t"}) {
		t.Errorf("users of jq %q", got)
	}
}

// new --from copies a built-in or one of yours, with a first line that
// says whence; NAME there already or FEATURE unknown are refused.
func TestFeaturesNewFrom(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	editor := filepath.Join(t.TempDir(), "ed")
	os.WriteFile(editor, []byte("#!/bin/sh\nexit 0\n"), 0o755) // keeps the copy
	t.Setenv("VISUAL", editor)
	b, _ := guest.Builtin()
	dir := filepath.Join(cfg, "vmchamp", "features")
	ctx := t.Context()
	if err := newFeature(ctx, dir, "mydocker", "docker", b); err != nil {
		t.Fatal(err)
	}
	src, _ := guest.BuiltinSource("docker")
	got, _ := os.ReadFile(filepath.Join(dir, "mydocker.toml"))
	if want := "# copied from docker (built-in); change it, then vmchamp features test mydocker\n" + string(src); string(got) != want {
		t.Errorf("mydocker.toml %q, want %q", got, want)
	}
	// A copy of one of yours with groups in its filter defines them
	// twice: it is made, and does not read until they are renamed.
	if err := newFeature(ctx, dir, "twice", "mydocker", b); err == nil || !strings.Contains(err.Error(), "does not read") {
		t.Errorf("new twice --from mydocker: %v", err)
	}
	if err := newFeature(ctx, dir, "mybuild", "build", b); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "mybuild.toml"))
	if err := newFeature(ctx, dir, "mine", "mybuild", b); err != nil {
		t.Fatal(err)
	}
	got2, _ := os.ReadFile(filepath.Join(dir, "mine.toml"))
	if want := "# copied from mybuild (yours); change it, then vmchamp features test mine\n" + string(got); string(got2) != want {
		t.Errorf("mine.toml %q, want %q", got2, want)
	}
	if err := newFeature(ctx, dir, "mine", "build", b); err == nil || !strings.Contains(err.Error(), "there already") {
		t.Errorf("new mine again: %v", err)
	}
	for _, from := range []string{"nope", "../x"} {
		if err := newFeature(ctx, dir, "other", from, b); err == nil || !strings.Contains(err.Error(), "no feature "+from+" to copy") {
			t.Errorf("--from %s: %v", from, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "other.toml")); err == nil {
		t.Error("other.toml made from an unknown feature")
	}
	if err := newFeature(ctx, dir, "docker", "build", b); err == nil || !strings.Contains(err.Error(), "built-in") {
		t.Errorf("new docker --from build: %v", err)
	}
	// Every built-in reads as a feature of yours once copied.
	for n := range b {
		src, ok := guest.BuiltinSource(n)
		if !ok {
			t.Fatalf("no source of %s", n)
		}
		if _, err := checkFeature("my"+n, src, b); err != nil {
			t.Errorf("a copy of %s: %v", n, err)
		}
	}
	if _, ok := guest.BuiltinSource("nope"); ok {
		t.Error("source of nope")
	}
}

func TestListFeatures(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	dir := filepath.Join(cfg, "vmchamp", "features")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "rg.toml"), []byte("# ripgrep\nsummary = \"ripgrep\"\n[packages]\ndebian = [\"ripgrep\"]\nfedora = [\"ripgrep\",]\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "bad.toml"), []byte("{"), 0o644)
	os.WriteFile(filepath.Join(dir, "old.jsonc"), []byte(`{"summary": "old", "packages": {"default": ["x"]}}`), 0o644) // not read
	t.Chdir(t.TempDir())                                                                                               // no project
	var w bytes.Buffer
	if err := listFeatures(&w, true); err != nil {
		t.Fatal(err)
	}
	if got := w.String(); got != "build\nchrome\ndocker\nmise\npodman\nrg\nvmchamp\n" {
		t.Errorf("names %q", got)
	}
	w.Reset()
	if err := listFeatures(&w, false); err != nil {
		t.Fatal(err)
	}
	got := w.String()
	if strings.Contains(got, "Families") {
		t.Errorf("list %q names the families", got)
	}
	for _, want := range []string{"rg       yours     debian,ubuntu,fedora  any                    ripgrep", "build    built-in  all                   any                    C/C++", "docker   built-in  all                   vm                     Docker", "vmchamp  built-in  all                   vm; docker|podman|kvm  vmchamp", "bad.toml",
		"\nyours are in " + dir + " · vmchamp features new NAME\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("list %q, want %q", got, want)
		}
	}
}

func TestParseInterleaved(t *testing.T) {
	fl, o := featuresFlags()
	fl.Init("features", flag.ContinueOnError)
	pos := parseInterleaved(fl, []string{"test", "--vm", "build", "--distro", "debian,alma9"})
	if !slices.Equal(pos, []string{"test", "build"}) || !*o.vm || *o.distro != "debian,alma9" {
		t.Errorf("%q vm=%v distro=%q", pos, *o.vm, *o.distro)
	}
}

func TestTestDistros(t *testing.T) {
	ds, err := testDistros("")
	if err != nil || len(ds) != 5 {
		t.Fatalf("%v %v", ds, err)
	}
	var fams []string
	for _, d := range ds {
		fams = append(fams, distroFamily(d.Name))
	}
	var want []string
	for _, f := range guest.Families {
		want = append(want, f.Name)
	}
	if !slices.Equal(fams, want) {
		t.Errorf("default families %q, want %q", fams, want)
	}
	if ds, err := testDistros("rhel, debian,debian"); err != nil || len(ds) != 2 || ds[0].Name != "alma10" {
		t.Errorf("rhel, debian: %v %v", ds, err)
	}
	if all, err := testDistros("all"); err != nil || len(all) != len(allDistros()) {
		t.Errorf("all: %v", err)
	}
	if _, err := testDistros("nope"); err == nil {
		t.Error("nope")
	}
	for _, d := range allDistros() {
		if distroFamily(d.Name) == "" {
			t.Errorf("%s has no family", d.Name)
		}
	}
}

// The second positional after a subcommand (features edit <name>): the
// names of subNames, then nothing.
func TestBashCompletionSubNames(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	bin := filepath.Join(t.TempDir(), "vmchamp")
	old := compExe
	compExe = bin
	t.Cleanup(func() { compExe = old })
	os.WriteFile(bin, []byte("#!/bin/sh\n[ \"$*\" = 'internal complete features' ] && printf 'build\\nrg\\n'\n"), 0o755)
	fixture := []compCommand{{name: "features", flags: []compFlag{{name: "vm", boolean: true}}, args: featuresCommands, subNames: featureNames}}
	var b strings.Builder
	if err := bashCompletion(&b, fixture); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", "--norc", "--noprofile", "-c", b.String()+`
COMP_WORDS=(vmchamp features "") COMP_CWORD=2; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp features edit "") COMP_CWORD=3; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp features test --vm r) COMP_CWORD=4; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp features test rg "") COMP_CWORD=4; _vmchamp; echo "[${COMPREPLY[*]}]"`).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := string(out), "new edit rm test\nbuild rg\nrg\n[]\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
