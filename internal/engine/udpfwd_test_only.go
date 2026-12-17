// TEST ONLY: remove before merge to master.

package engine

import (
	"os"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// testUDPFwdArgs is netd's --test-udpfwd for VMCHAMP_TEST_UDPFWD
// (netd.TestUDPFwdEnv), none without it. TEST ONLY.
func testUDPFwdArgs() ([]string, error) {
	v, ok := os.LookupEnv(netd.TestUDPFwdEnv)
	if !ok {
		return nil, nil
	}
	ports, err := netd.ParseTestUDPFwd(v)
	if err != nil {
		return nil, err
	}
	return []string{"--test-udpfwd", netd.FormatTestUDPFwd(ports)}, nil
}
