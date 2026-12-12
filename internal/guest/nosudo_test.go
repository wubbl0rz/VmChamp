package guest

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

const noSudoInfo = "name=smol\nssh=smol.1a2b.vmchamp\nuser=max\nkind=vm\nkernel=own\nnetwork=internet\nhost_alias=\nsudo=no\n"

// vmchamp-info says whether the user has sudo: Setup's sudo=no, else yes;
// without, root's ssh host on the host, with the setup's ID (InfoSSH).
func TestInfoSudo(t *testing.T) {
	fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, InfoFile: noSudoInfo})
	in, err := GatherInfo()
	if err != nil {
		t.Fatal(err)
	}
	if in.Sudo || !NoSudo() {
		t.Errorf("sudo=no: Sudo %v, NoSudo %v", in.Sudo, NoSudo())
	}
	var b bytes.Buffer
	WriteInfo(&b, in, false, true, false)
	if !strings.Contains(b.String(), "\n    sudo        no · root only from the host (ssh root.smol.1a2b.vmchamp)\n                no root in here:") {
		t.Errorf("text:\n%s", b.String())
	}
	b.Reset()
	WriteInfo(&b, in, true, false, false)
	if !strings.Contains(b.String(), `"sudo": false`) {
		t.Errorf("json:\n%s", b.String())
	}
	fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, InfoFile: strings.Replace(noSudoInfo, "sudo=no", "sudo=yes", 1)})
	if in, _ := GatherInfo(); !in.Sudo || NoSudo() {
		t.Error("sudo=yes: no sudo")
	}
}

// Only root installs (the layer build); anyone else is pointed at
// setup, sudo or not.
func TestInstallNotRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root it installs")
	}
	fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, InfoFile: noSudoInfo})
	var out bytes.Buffer
	err := Install(&out, []string{"podman"})
	if !errors.Is(err, ErrNotRoot) || !strings.Contains(err.Error(), "vmchamp features add") {
		t.Errorf("install: %v", err)
	}
}
