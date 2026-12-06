//go:build vmlive

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// guestBinCheck: a vm machine has this vmchamp at /.vmchamp/vmchamp,
// read-only even for root (remounted rw too: virtiofsd refuses), the
// hostname unit ran it (vmchamp internal guest hostname) and vmchamp-reclaimd
// runs from it, where the guest's kernel has cgroup v2's memory.reclaim
// (Linux 5.19; not Ubuntu 22.04's 5.15 nor Alma 8's 4.18): else its
// unit's condition leaves it inactive.
func guestBinCheck(t *testing.T, m *machine) {
	b, err := os.ReadFile(live.bin)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	out := m.sh(t, `sha256sum /.vmchamp/vmchamp | cut -d' ' -f1; findmnt -no FSTYPE,OPTIONS /.vmchamp; `+
		`if sudo touch /.vmchamp/x 2>/dev/null; then echo writable; else echo read-only; fi; `+
		`sudo mount -o remount,rw /.vmchamp 2>/dev/null; `+
		`if sudo sh -c 'echo x >> /.vmchamp/vmchamp' 2>/dev/null; then echo writable; else echo read-only; fi; `+
		`sudo mount -o remount,ro /.vmchamp 2>/dev/null; `+
		`sudo journalctl -b --no-pager -o cat -u vmchamp-hostname | grep -c 'vmchamp internal guest hostname:'; `+
		`systemctl is-active vmchamp-reclaimd; `+
		`if test -e /sys/fs/cgroup/memory.reclaim; then echo reclaim; else echo no-reclaim; fi`)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 7 {
		t.Fatalf("%s: guest binary:\n%s", m.name, indent(out))
	}
	if lines[0] != hex.EncodeToString(sum[:]) {
		t.Errorf("/.vmchamp/vmchamp is not this vmchamp: %s", lines[0])
	}
	if !strings.HasPrefix(lines[1], "virtiofs ro,") {
		t.Errorf("/.vmchamp mounted %q, want virtiofs ro", lines[1])
	}
	if lines[2] != "read-only" || lines[3] != "read-only" {
		t.Errorf("root in the guest writes /.vmchamp: %q, remounted rw: %q", lines[2], lines[3])
	}
	if lines[4] == "0" {
		t.Errorf("vmchamp-hostname did not run vmchamp internal guest hostname")
	}
	switch {
	case lines[6] == "reclaim" && lines[5] != "active":
		t.Errorf("vmchamp-reclaimd: %s", lines[5])
	case lines[6] != "reclaim" && lines[5] != "inactive":
		t.Errorf("vmchamp-reclaimd: %s, without /sys/fs/cgroup/memory.reclaim (want inactive: its unit's condition)", lines[5])
	case lines[6] != "reclaim":
		t.Logf("no /sys/fs/cgroup/memory.reclaim in the guest: vmchamp-reclaimd rightly does not run")
	}
}

// balloonFReporting is VIRTIO_BALLOON_F_REPORTING, the feature bit of
// free page reporting: its index in a virtio device's features in sysfs.
const balloonFReporting = 5

// reclaimCheck: free page reporting gives what the guest frees back to
// the host. 512 MiB written to a tmpfs and removed: qemu's shared
// memory (the guest's RAM, a memfd) grows by it and falls again.
// A guest kernel without free page reporting (Linux 5.7; the balloon's
// feature bit VIRTIO_BALLOON_F_REPORTING not taken) skips it.
func reclaimCheck(t *testing.T, m *machine) {
	feat := strings.TrimSpace(m.sh(t, "cat /sys/bus/virtio/drivers/virtio_balloon/virtio*/features"))
	if len(feat) <= balloonFReporting {
		t.Fatalf("%s: no balloon's features: %q", m.name, feat)
	}
	if feat[balloonFReporting] != '1' {
		t.Skipf("the guest's balloon driver takes no free page reporting (features %s)", feat)
	}
	pid := m.pidOf("qemu.pid")
	shmem := func() int {
		b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "RssShmem:"); ok {
				kb, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(v), " kB"))
				return kb >> 10
			}
		}
		return -1
	}
	before := shmem()
	m.sh(t, "sudo mkdir -p /run/vmchamp-fpr && sudo mount -t tmpfs -o size=600m tmpfs /run/vmchamp-fpr && sudo dd if=/dev/zero of=/run/vmchamp-fpr/f bs=1M count=512 status=none && sync")
	full := shmem()
	m.sh(t, "sudo umount /run/vmchamp-fpr && sudo rmdir /run/vmchamp-fpr")
	waitUntil(t, time.Minute, "qemu's memory to fall again", func() (bool, string) {
		now := shmem()
		return full-now >= 384, fmt.Sprintf("RssShmem before %d MiB, full %d, now %d", before, full, now)
	})
	t.Logf("RssShmem before %d MiB, with 512 MiB in a tmpfs %d, after %d", before, full, shmem())
}
