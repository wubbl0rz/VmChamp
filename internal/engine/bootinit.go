package engine

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// The builder bootstrap's PID 1 is vmchamp itself as the initramfs's /init:
// it loads modules, sets up the network from the cmdline, runs
// bootstrapScript and powers off.

// Files the init reads in the initramfs.
const (
	initModuleOrder = "/lib/vmchamp-modules/order" // module paths, load order
	initScript      = "/bootstrap.sh"
)

// The cmdline parameters of the bootstrap's network.
const (
	cmdlineIP  = "vmchamp.ip"  // 10.0.2.15/24
	cmdlineGW  = "vmchamp.gw"  // 10.0.2.1
	cmdlineDNS = "vmchamp.dns" // 10.0.2.1
)

// bootstrapRCPrefix starts the init's last console line, the script's rc.
// It is also written to the out disk's end (bootstrapRCRecord): poweroff's
// kernel messages sometimes drown it on the console.
const bootstrapRCPrefix = "VMCHAMP-BOOTSTRAP-RC="

// bootstrapRCSize is one sector at the out disk's end; the kernel and initrd tar is at its start.
const bootstrapRCSize = 512

// bootstrapRCRecord is the zero-padded "prefix rc\n" record for rc.
func bootstrapRCRecord(rc int) []byte {
	b := make([]byte, bootstrapRCSize)
	copy(b, bootstrapRCPrefix+strconv.Itoa(rc)+"\n")
	return b
}

// parseBootstrapRCRecord returns the record's rc; ok false if the init never wrote it.
func parseBootstrapRCRecord(b []byte) (int, bool) {
	s, ok := strings.CutPrefix(string(b), bootstrapRCPrefix)
	if !ok {
		return 0, false
	}
	s, _, ok = strings.Cut(s, "\n")
	if !ok || s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	rc, err := strconv.Atoi(s)
	return rc, err == nil
}

// IsInit tells whether this process is the bootstrap's PID 1.
func IsInit() bool { return os.Getpid() == 1 && len(os.Args) > 0 && os.Args[0] == "/init" }

// initNet is the bootstrap's network, from the cmdline.
type initNet struct {
	IP  netip.Prefix
	GW  netip.Addr
	DNS netip.Addr // invalid: none
}

// parseInitNet reads vmchamp.ip, .gw and .dns from a cmdline.
func parseInitNet(cmdline string) (initNet, error) {
	var n initNet
	var err error
	for _, f := range strings.Fields(cmdline) {
		k, v, _ := strings.Cut(f, "=")
		switch k {
		case cmdlineIP:
			n.IP, err = netip.ParsePrefix(v)
		case cmdlineGW:
			n.GW, err = netip.ParseAddr(v)
		case cmdlineDNS:
			n.DNS, err = netip.ParseAddr(v)
		}
		if err != nil {
			return n, fmt.Errorf("%s: %w", k, err)
		}
	}
	switch {
	case !n.IP.IsValid() || !n.IP.Addr().Is4():
		return n, fmt.Errorf("no IPv4 %s=", cmdlineIP)
	case !n.GW.Is4() || !n.IP.Contains(n.GW):
		return n, fmt.Errorf("%s= is no IPv4 address in %s", cmdlineGW, n.IP)
	case n.DNS.IsValid() && !n.DNS.Is4():
		return n, fmt.Errorf("%s= is no IPv4 address", cmdlineDNS)
	}
	return n, nil
}
