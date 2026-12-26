package usbip

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

// VHCIDir is vhci-hcd's first controller in sysfs.
const VHCIDir = "/sys/devices/platform/vhci_hcd.0"

// LoadVHCI loads vhci-hcd if its controller is not there yet.
func LoadVHCI() error {
	if _, err := os.Stat(VHCIDir); err == nil {
		return nil
	}
	out, err := exec.Command("modprobe", "vhci-hcd").CombinedOutput()
	if _, serr := os.Stat(VHCIDir); serr == nil {
		return nil
	}
	if err != nil {
		return fmt.Errorf("modprobe vhci-hcd: %v: %s", err, out)
	}
	return errors.New("vhci-hcd: no controller after loading it")
}

// Attach hands the connected socket fd, on which the import of d was made,
// to vhci-hcd: the kernel takes it over (it keeps its own reference), and d
// shows up in the guest. It returns the port d got.
func Attach(fd int, d DeviceInfo) (int, error) {
	if err := LoadVHCI(); err != nil {
		return 0, err
	}
	ports, err := vhciPorts()
	if err != nil {
		return 0, err
	}
	free := freePorts(ports, d.Speed)
	if len(free) == 0 {
		return 0, errors.New("vhci-hcd: no free port")
	}
	for _, p := range free {
		err = os.WriteFile(filepath.Join(VHCIDir, "attach"), []byte(attachLine(p, fd, d)), 0)
		if err == nil {
			return p, nil
		}
		if !errors.Is(err, syscall.EBUSY) {
			break
		}
	}
	return 0, fmt.Errorf("vhci-hcd: attach: %w", err)
}

// vhciPorts are the ports of all controllers.
func vhciPorts() ([]vhciPort, error) {
	files, _ := filepath.Glob(filepath.Join(VHCIDir, "status*"))
	var ports []vhciPort
	for _, f := range files {
		r, err := os.Open(f)
		if err != nil {
			return nil, err
		}
		ps, err := parseVHCIStatus(r)
		r.Close()
		if err != nil {
			return nil, err
		}
		ports = append(ports, ps...)
	}
	return ports, nil
}

// waitUsed waits until the kernel read the device on port and gave it an
// address: before that lsusb does not have it, attached or not.
func waitUsed(port int, wait time.Duration) error {
	for end := time.Now().Add(wait); ; time.Sleep(100 * time.Millisecond) {
		ports, err := vhciPorts()
		if err != nil {
			return err
		}
		if slices.ContainsFunc(ports, func(p vhciPort) bool { return p.Port == port && p.Used }) {
			return nil
		}
		if time.Now().After(end) {
			return errors.New("the kernel cannot read the device (journalctl -k in the machine says more)")
		}
	}
}
