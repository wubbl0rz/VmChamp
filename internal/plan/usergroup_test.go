package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// From gid 1000 on the user step is what it was: Linux bases keep their
// hashes. Below, a system group on the host gid moves away, so the
// user's primary group has the user's name (a Mac's gid 20 is dialout
// in Debian); the user's own group and users stay.
func TestFreeGID(t *testing.T) {
	for _, gid := range []int{100, 1000, 1001, 65534} {
		if s := freeGIDStep(gid, "champ"); s != "" {
			t.Errorf("gid %d: %q", gid, s)
		}
	}
	for _, d := range Distros {
		df, _ := BaseDockerfile(&project.Project{Dir: "/p", Name: "p", User: "champ", UID: 501, GID: 20}, d, Host{}, false)
		if !strings.Contains(userStep(t, df), "groupmod -g") {
			t.Errorf("%s: no groupmod for gid 20", d.Name)
		}
	}
	for _, tc := range []struct {
		name   string
		gid    int
		groups string // name:gid lines
		want   string // the commands run besides useradd, mkdir, chown
	}{
		{"dialout moves", 20, "root:0 dialout:20 foo:999", "groupmod -g 998 dialout\nfind / -xdev -gid 20 -exec chgrp -h 998 {} +\ngroupadd -g 20 champ\n"},
		{"free gid", 20, "root:0 users:100", "groupadd -g 20 champ\n"},
		{"users kept", 100, "root:0 users:100", ""},
		{"own group kept", 20, "root:0 champ:20", ""},
	} {
		df, _ := BaseDockerfile(&project.Project{Dir: "/p", Name: "p", User: "champ", UID: 501, GID: tc.gid}, Debian, Host{}, false)
		step := userStep(t, df)
		bin := t.TempDir()
		log, groups := filepath.Join(bin, "log"), filepath.Join(bin, "groups")
		os.WriteFile(groups, []byte(strings.ReplaceAll(tc.groups, " ", "\n")+"\n"), 0o644)
		stub := func(name, body string) {
			if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		stub("getent", `while IFS=: read n i; do if [ "$2" = "$n" ] || [ "$2" = "$i" ]; then echo "$n:x:$i:"; exit 0; fi; done < `+groups+`; exit 2`)
		stub("groupmod", `echo "groupmod $*" >> `+log+`; while IFS=: read n i; do if [ "$n" = "$3" ]; then i=$2; fi; echo "$n:$i"; done < `+groups+` > `+groups+`.new && mv `+groups+`.new `+groups)
		for _, c := range []string{"groupadd", "useradd", "mkdir", "chown", "find"} {
			stub(c, `echo "`+c+` $*" >> `+log)
		}
		cmd := exec.Command("/bin/sh", "-c", step)
		cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", tc.name, err, out)
		}
		b, _ := os.ReadFile(log)
		g := strconv.Itoa(tc.gid)
		want := tc.want + "useradd -m -u 501 -g " + g + " -N -s /bin/bash champ\nmkdir -p /work\nchown champ:" + g + " /work\n"
		if string(b) != want {
			t.Errorf("%s: ran\n%s\nwant\n%s", tc.name, b, want)
		}
	}
}
