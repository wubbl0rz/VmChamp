package plan

import (
	"runtime"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// An emulated arm64 base is built FROM the local name of the arm64 image
// with arm64's kernel step; the host's keeps From and its hash.
func TestEmulatedBase(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("emulation is for amd64 hosts")
	}
	p := &project.Project{Name: "p", User: "u", UID: 1000, GID: 1000}
	host, _ := BaseDockerfile(p, Fedora, Host{Arch: "amd64"}, true)
	if !strings.HasPrefix(host, "FROM "+Fedora.From+"\n") || strings.Contains(host, "kernel-modules-extra") {
		t.Errorf("amd64:\n%s", host[:200])
	}
	arm, _ := BaseDockerfile(p, Fedora, Host{Arch: "arm64"}, true)
	if !strings.HasPrefix(arm, "FROM localhost/vmchamp-arm64/"+Fedora.From+"\n") || !strings.Contains(arm, "kernel-modules-extra") {
		t.Errorf("arm64:\n%s", arm[:200])
	}
	if Fedora.FromOn("") != Fedora.From || Fedora.FromOn("amd64") != Fedora.From {
		t.Error("the host's arch takes From")
	}
}
