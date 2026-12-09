package upgrade

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// fakeManagers makes the host have the tools in have, each answering
// for the files in owns (path: its answer) and failing for others.
func fakeManagers(t *testing.T, have []string, owns map[string]map[string]string) *[]string {
	t.Helper()
	var asked []string
	oldLook, oldQuery := lookPath, query
	t.Cleanup(func() { lookPath, query = oldLook, oldQuery })
	lookPath = func(name string) (string, error) {
		if slices.Contains(have, name) {
			return "/usr/bin/" + name, nil
		}
		return "", exec.ErrNotFound
	}
	query = func(_ context.Context, name string, args ...string) ([]byte, error) {
		path := args[len(args)-1]
		asked = append(asked, name+" "+path)
		if out, ok := owns[name][path]; ok {
			return []byte(out), nil
		}
		return []byte("no path found matching pattern " + path + "\n"), errors.New("exit status 1")
	}
	return &asked
}

func TestPackageOwner(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		have  []string
		owns  map[string]map[string]string
		paths []string
		want  string // Message, "" none
	}{
		{"apt", []string{"dpkg-query"}, map[string]map[string]string{"dpkg-query": {"/usr/bin/vmchamp": "vmchamp: /usr/bin/vmchamp\n"}},
			[]string{"/usr/bin/vmchamp"}, "/x is installed by apt (package vmchamp): update it with sudo apt update && sudo apt install vmchamp"},
		{"apt by the link's path", []string{"dpkg-query"}, map[string]map[string]string{"dpkg-query": {"/bin/vmchamp": "vmchamp, other: /bin/vmchamp\n"}},
			[]string{"/bin/vmchamp", "/usr/bin/vmchamp"}, "/x is installed by apt (package vmchamp): update it with sudo apt update && sudo apt install vmchamp"},
		{"dpkg diversion only", []string{"dpkg-query"}, map[string]map[string]string{"dpkg-query": {"/usr/bin/vmchamp": "diversion by foo from: /usr/bin/vmchamp\n"}},
			[]string{"/usr/bin/vmchamp"}, ""},
		{"rpm", []string{"dpkg-query", "rpm"}, map[string]map[string]string{"rpm": {"/usr/bin/vmchamp": "vmchamp\n"}},
			[]string{"/usr/bin/vmchamp"}, "/x is installed by rpm (package vmchamp): update it with your package manager (dnf, zypper)"},
		{"dnf", []string{"rpm", "dnf"}, map[string]map[string]string{"rpm": {"/usr/bin/vmchamp": "vmchamp\n"}},
			[]string{"/usr/bin/vmchamp"}, "/x is installed by dnf (package vmchamp): update it with sudo dnf upgrade --refresh vmchamp"},
		{"zypper", []string{"rpm", "zypper"}, map[string]map[string]string{"rpm": {"/usr/bin/vmchamp": "vmchamp\n"}},
			[]string{"/usr/bin/vmchamp"}, "/x is installed by zypper (package vmchamp): update it with sudo zypper refresh && sudo zypper update vmchamp"},
		{"pacman", []string{"pacman"}, map[string]map[string]string{"pacman": {"/usr/bin/vmchamp": "vmchamp-bin\n"}},
			[]string{"/usr/bin/vmchamp"}, "/x is installed by pacman (package vmchamp-bin): update it with sudo pacman -Syu"},
		// pacman -Qqm names a foreign package: one from the AUR.
		{"pacman, AUR", []string{"pacman"}, map[string]map[string]string{"pacman": {"/usr/bin/vmchamp": "vmchamp-bin\n", "vmchamp-bin": "vmchamp-bin\n"}},
			[]string{"/usr/bin/vmchamp"}, "/x is installed by pacman (package vmchamp-bin): update it with your AUR helper (yay -Syu, paru -Syu) or makepkg -si in its AUR clone"},
		{"pacman, AUR -git", []string{"pacman"}, map[string]map[string]string{"pacman": {"/usr/bin/vmchamp": "vmchamp-git\n", "vmchamp-git": "vmchamp-git\n"}},
			[]string{"/usr/bin/vmchamp"}, "/x is installed by pacman (package vmchamp-git): update it with your AUR helper (yay -Syu --devel, paru -Syu --devel) or makepkg -si in its AUR clone"},
		{"homebrew", nil, nil, []string{"/opt/homebrew/bin/vmchamp", "/opt/homebrew/Cellar/vmchamp/1.4.2/bin/vmchamp"}, "/x is installed by Homebrew: update it with brew upgrade vmchamp"},
		{"nix", nil, nil, []string{"/nix/store/abc-vmchamp-1.4.2/bin/vmchamp"}, "/x is installed by Nix: update it with Nix"},
		{"none of them", []string{"dpkg-query", "rpm", "pacman"}, nil, []string{"/home/u/.local/bin/vmchamp"}, ""},
		{"no tools", nil, nil, []string{"/usr/local/bin/vmchamp"}, ""},
	} {
		fakeManagers(t, c.have, c.owns)
		got := ""
		if o := PackageOwner(ctx, c.paths...); o != nil {
			got = o.Message("/x")
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Only the tools the host has are asked.
func TestPackageOwnerAsks(t *testing.T) {
	asked := fakeManagers(t, []string{"rpm"}, nil)
	PackageOwner(context.Background(), "/a")
	if strings.Join(*asked, ",") != "rpm /a" {
		t.Errorf("asked %q", *asked)
	}
}
