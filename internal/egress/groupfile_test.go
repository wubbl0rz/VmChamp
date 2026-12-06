package egress

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseGroupsFile(t *testing.T) {
	gs, errs := ParseGroups([]byte(`# office
group @office
  include 10.10.0.0/16
  include 10.20.0.0/16
  exclude 10.10.5.0/24   # server net

group @bad
  include 10.0.0.0/8
  include example.com
allow name/https example.com:@https
group @names
  include *.example.com
`), OriginGlobal)
	var msgs []string
	for _, e := range errs {
		msgs = append(msgs, e.Error())
	}
	want := []string{
		"line 9: include example.com: example.com is a name, 10.0.0.0/8 an address: a group holds one kind (addresses, names or ports)",
		"line 10: allow name/https example.com:@https: a rule: this file has only groups (group @name and its include and exclude lines); rules go in a project's rules file (vmchamp filter)",
	}
	if !slices.Equal(msgs, want) {
		t.Errorf("errors\n%s\nwant\n%s", strings.Join(msgs, "\n"), strings.Join(want, "\n"))
	}
	if len(gs) != 3 || gs[0].Name != "@office" || gs[1].Name != "@bad" || gs[2].Name != "@names" {
		t.Fatalf("groups %+v", gs)
	}
	if gs[0].Broken != "" || gs[1].Broken == "" || gs[2].Broken != "" || gs[0].Origin != OriginGlobal {
		t.Errorf("broken %q %q %q", gs[0].Broken, gs[1].Broken, gs[2].Broken)
	}
	if !slices.Equal(gs[0].Exclude, []string{"10.10.5.0/24"}) {
		t.Errorf("@office %+v", gs[0])
	}
	// FormatGroups writes what ParseGroups reads.
	text := FormatGroups([]Group{gs[0], gs[2]})
	again, errs := ParseGroups([]byte(text), OriginGlobal)
	if errs != nil || len(again) != 2 || !slices.Equal(again[0].Include, gs[0].Include) || !slices.Equal(again[0].Exclude, gs[0].Exclude) {
		t.Errorf("again %+v %v from\n%s", again, errs, text)
	}
	if !strings.HasPrefix(text, "group @office\n  include 10.10.0.0/16\n") || !strings.Contains(text, "\n\ngroup @names\n") {
		t.Errorf("format\n%s", text)
	}
	// A rule with a broken global group opens nothing; its own groups
	// are usable.
	rs, perrs := Parse([]byte("allow ip/tcp @bad:22\nallow ip/tcp @office:22\n"), []GroupSource{StaticSource(gs...)})
	if len(perrs) != 0 || rs.Len() != 2 || rs.rules[0].Broken() == "" || rs.rules[1].Broken() != "" {
		t.Errorf("rules %d %v", rs.Len(), perrs)
	}
}

func TestCheckGroupName(t *testing.T) {
	for name, want := range map[string]string{
		"@docker-hub": "",
		"@https":      "", // the user's hides vmchamp's (Hidden)
		"@ipv4":       "@ipv4 is reserved for a later version",
		"docker":      "docker: a group's name is @ and lower case letters, digits, - or _ (@office)",
		"@Docker":     "@Docker: a group's name",
	} {
		err := CheckGroupName(name)
		if (err == nil) != (want == "") || err != nil && !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	if k, errs := CheckGroup(Group{Name: "@x", Include: []string{"a.example", "*.b.example"}}); k != GroupName || errs != nil {
		t.Errorf("names: %v %v", k, errs)
	}
	if _, errs := CheckGroup(Group{Name: "@x", Include: []string{"@y"}}); len(errs) != 1 {
		t.Errorf("a group in a group: %v", errs)
	}
}

// GlobalSource reads the file again when it changes, and only then
// changes its revision; a file with errors makes its rules open nothing.
func TestGlobalSource(t *testing.T) {
	old := checkEvery
	checkEvery = 0
	defer func() { checkEvery = old }()
	path := filepath.Join(t.TempDir(), "groups")
	src := GlobalSource(path)
	gs, rev, err := src.Groups()
	if gs != nil || err != nil {
		t.Fatalf("no file: %v %v", gs, err)
	}
	if _, rev2, _ := src.Groups(); rev2 != rev {
		t.Errorf("rev %d → %d without a change", rev, rev2)
	}
	os.WriteFile(path, []byte("group @office\n  include 10.10.0.0/16\n"), 0o600)
	gs, rev2, err := src.Groups()
	if len(gs) != 1 || err != nil || rev2 == rev {
		t.Fatalf("after write: %v %d %v", gs, rev2, err)
	}
	// The same groups, written otherwise: the same revision.
	os.WriteFile(path, []byte("# mine\ngroup @office\n  include 10.10.0.0/16\n"), 0o600)
	if _, rev3, _ := src.Groups(); rev3 != rev2 {
		t.Errorf("rev %d → %d for a comment", rev2, rev3)
	}
	// A file with an error: its last good version stays (all of its
	// groups), an error of the source says so; a group only the bad
	// version has is unknown, so broken.
	os.WriteFile(path, []byte("group @office\n  include 10.10.0.0/16\n  include x.example\n\ngroup @new\n  include 1.2.3.4/32\n"), 0o600)
	rs, errs := Parse([]byte("allow ip/tcp @office:22\nallow ip/tcp @new:22\n"), []GroupSource{src})
	var gfe *GroupsFileError
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "the global groups ("+path+"): line 3") || !errors.As(errs[0], &gfe) || gfe.Kept.IsZero() {
		t.Errorf("errors %v", errs)
	}
	if rs.Len() != 2 || rs.rules[0].Broken() != "" || rs.rules[1].Broken() == "" {
		t.Errorf("rules %d, broken %q %q", rs.Len(), rs.rules[0].Broken(), rs.rules[1].Broken())
	}
	if st := src.State(); len(st.Errors) != 1 || st.Good.IsZero() {
		t.Errorf("state %+v", st)
	}
	// Read first with errors (netd started then): all of its groups broken.
	rs, errs = Parse([]byte("allow ip/tcp @office:22\nallow ip/tcp @new:22\n"), []GroupSource{GlobalSource(path)})
	if len(errs) != 1 || !errors.As(errs[0], &gfe) || !gfe.Kept.IsZero() || !strings.Contains(errs[0].Error(), "count as broken") {
		t.Errorf("errors of a fresh source %v", errs)
	}
	if rs.Len() != 2 || rs.rules[0].Broken() == "" || rs.rules[1].Broken() != BrokenByErrors {
		t.Errorf("fresh: rules %d, broken %q %q", rs.Len(), rs.rules[0].Broken(), rs.rules[1].Broken())
	}
	// One that does not read: no groups, rules with unknown groups broken.
	os.Remove(path)
	os.Mkdir(path, 0o700)
	rs, errs = Parse([]byte("allow ip/tcp @office:22\n"), []GroupSource{src})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "do not read") || rs.Len() != 1 || rs.rules[0].Broken() == "" {
		t.Errorf("unreadable: %v, %d rules", errs, rs.Len())
	}
}

// File follows a global group's change (netd: live).
func TestFileFollowsGlobal(t *testing.T) {
	old := checkEvery
	checkEvery = 0
	defer func() { checkEvery = old }()
	dir := t.TempDir()
	gpath, rpath := filepath.Join(dir, "groups"), filepath.Join(dir, "rules")
	os.WriteFile(gpath, []byte("group @mine\n  include a.example\n"), 0o600)
	os.WriteFile(rpath, []byte("allow name/https @mine:443\n"), 0o600)
	get := File(rpath, []GroupSource{GlobalSource(gpath)}, nil)
	if g, _, _ := get().Group("@mine"); !slices.Equal(g.Include, []string{"a.example"}) {
		t.Fatalf("@mine %+v", g)
	}
	os.WriteFile(gpath, []byte("group @mine\n  include b.example\n"), 0o600)
	if g, _, _ := get().Group("@mine"); !slices.Equal(g.Include, []string{"b.example"}) {
		t.Errorf("@mine after the change %+v", g)
	}
}

// A change of the global groups counts at the next call, without
// waiting for checkEvery (its mtime and size are looked at each time);
// unchanged, it is read once per checkEvery.
func TestGlobalSourceAtOnce(t *testing.T) {
	old, oldRead := checkEvery, readFile
	checkEvery = time.Hour
	reads := 0
	readFile = func(p string) ([]byte, error) { reads++; return os.ReadFile(p) }
	defer func() { checkEvery, readFile = old, oldRead }()
	dir := t.TempDir()
	gpath, rpath := filepath.Join(dir, "groups"), filepath.Join(dir, "rules")
	os.WriteFile(gpath, []byte("group @mine\n  include a.example\n"), 0o600)
	os.WriteFile(rpath, []byte("allow name/https @mine:443\n"), 0o600)
	get := File(rpath, []GroupSource{GlobalSource(gpath)}, nil)
	if !get().Resolves("a.example") {
		t.Fatal("first")
	}
	os.WriteFile(gpath, []byte("group @mine\n  include a.example\n  include b.example\n"), 0o600)
	if !get().Resolves("b.example") {
		t.Error("a change of the groups file not seen at once")
	}
	past := time.Now().Add(-2 * time.Hour)
	os.Chtimes(gpath, past, past)
	os.Chtimes(rpath, past, past)
	get()
	reads = 0
	for range 10 {
		get()
	}
	if reads != 0 {
		t.Errorf("unchanged files read %d times within checkEvery", reads)
	}
}
