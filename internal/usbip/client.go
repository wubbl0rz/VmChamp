package usbip

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Import asks the server on c for its device: the guest's end of the
// handshake. After it, c carries the device's URBs.
func Import(c io.ReadWriter) (DeviceInfo, error) {
	req := append(opHeader(opReqImport, 0), make([]byte, busIDSize)...)
	copy(req[8:], "1-1")
	if _, err := c.Write(req); err != nil {
		return DeviceInfo{}, fmt.Errorf("usbip: import: %w", err)
	}
	st, err := readOpHeader(c, opRepImport)
	if err != nil {
		return DeviceInfo{}, err
	}
	if st != 0 {
		return DeviceInfo{}, fmt.Errorf("usbip: the host refused the import (status %d)", st)
	}
	b := make([]byte, deviceSize)
	if _, err := io.ReadFull(c, b); err != nil {
		return DeviceInfo{}, fmt.Errorf("usbip: import: %w", err)
	}
	d := unmarshalDevice(b)
	return d, d.check()
}

// vhciPort is a port of vhci-hcd's root hubs, as its status file shows it.
type vhciPort struct {
	Port  int
	Super bool // on the SuperSpeed hub
	Free  bool
	Used  bool // the kernel gave its device an address
}

// States of a port: free (VDEV_ST_NULL), its device has an address
// (VDEV_ST_USED).
const (
	vdevStNull = 4
	vdevStUsed = 6
)

// parseVHCIStatus reads a vhci-hcd status file:
//
//	hub port sta spd dev      sockfd local_busid
//	hs  0000 004 000 00000000 000000 0-0
func parseVHCIStatus(r io.Reader) ([]vhciPort, error) {
	var ps []vhciPort
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 || f[0] == "hub" || f[0] == "prt" {
			continue
		}
		if f[0] != "hs" && f[0] != "ss" {
			return nil, fmt.Errorf("vhci status: %q", sc.Text())
		}
		port, e1 := strconv.Atoi(f[1])
		sta, e2 := strconv.Atoi(f[2])
		if e1 != nil || e2 != nil {
			return nil, fmt.Errorf("vhci status: %q", sc.Text())
		}
		ps = append(ps, vhciPort{Port: port, Super: f[0] == "ss", Free: sta == vdevStNull, Used: sta == vdevStUsed})
	}
	return ps, sc.Err()
}

// freePorts are the ports a device of speed may take, in order.
func freePorts(ps []vhciPort, speed uint32) []int {
	var out []int
	for _, p := range ps {
		if p.Free && p.Super == (speed >= SpeedSuper) {
			out = append(out, p.Port)
		}
	}
	return out
}

// attachLine is what vhci-hcd's attach file takes.
func attachLine(port, fd int, d DeviceInfo) string {
	return fmt.Sprintf("%d %d %d %d", port, fd, d.DevID(), d.Speed)
}
