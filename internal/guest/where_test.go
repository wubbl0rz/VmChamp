package guest

import (
	"errors"
	"strings"
	"testing"
)

// CheckVM: a vmchamp vm by its InfoFile, or before its first Setup by
// vmchamp.net on its kernel command line; never a host, a container
// machine or a container that sees a vm's command line.
func TestCheckVM(t *testing.T) {
	hostCmdline := "BOOT_IMAGE=/vmlinuz-6.12 root=UUID=1234 ro quiet\n"
	vmCmdline := "root=/dev/vda rw console=ttyS0 vmchamp.host=web vmchamp.net=filtered vmchamp.reclaim\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		vm    bool
		says  string
	}{
		{"host", map[string]string{"/proc/cmdline": hostCmdline}, false, "no /etc/vmchamp/machine"},
		{"host without /proc", nil, false, "no /etc/vmchamp/machine"},
		{"vm", map[string]string{InfoFile: "name=web\nkind=vm\nkernel=own\n", "/proc/cmdline": vmCmdline}, true, ""},
		{"vm before its first Setup", map[string]string{"/proc/cmdline": vmCmdline}, true, ""},
		{"vm, the command line of another", map[string]string{InfoFile: "kind=vm\nkernel=own\n", "/proc/cmdline": hostCmdline}, true, ""},
		{"container machine", map[string]string{InfoFile: "kind=container\nkernel=host\n", "/.dockerenv": "", "/proc/cmdline": hostCmdline}, false, "container machine"},
		// A container machine on a host that is a vmchamp vm sees the
		// vm's command line.
		{"container machine in a vm", map[string]string{InfoFile: "kind=container\nkernel=host\n", "/proc/cmdline": vmCmdline}, false, "container machine"},
		{"docker container in a vm", map[string]string{"/.dockerenv": "", "/proc/cmdline": vmCmdline}, false, "/.dockerenv"},
		{"podman container in a vm", map[string]string{"/run/.containerenv": "", "/proc/cmdline": vmCmdline}, false, "/run/.containerenv"},
		{"no kernel recorded", map[string]string{InfoFile: "name=web\n", "/proc/cmdline": vmCmdline}, false, `kernel=""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeRoot(t, tc.files)
			err := CheckVM()
			if tc.vm {
				if err != nil {
					t.Errorf("refused: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrNotVM) || !strings.Contains(err.Error(), tc.says) {
				t.Errorf("err %v, want ErrNotVM saying %q", err, tc.says)
			}
		})
	}
}
