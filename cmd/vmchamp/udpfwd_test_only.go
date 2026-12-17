// TEST ONLY: remove before merge to master.
//
// VMCHAMP_TEST_UDPFWD (netd.TestUDPFwdEnv): a test-only UDP relay of a vm
// machine's ports on the host's 127.0.0.1 (internal/netd/udpfwd_test_only.go),
// for Sunshine in the machine and Moonlight on the host.

package main

import (
	"cmp"
	"fmt"
	"io"
	"os"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// checkTestUDPFwd fails a start whose VMCHAMP_TEST_UDPFWD does not parse or
// does not fit the machine, and warns once that the relay is on. The engine
// (vmBoot) reads the variable again and passes it to netd. TEST ONLY.
func checkTestUDPFwd(w io.Writer, s *settings.Settings) error {
	v, ok := os.LookupEnv(netd.TestUDPFwdEnv)
	if !ok {
		return nil
	}
	ports, err := netd.ParseTestUDPFwd(v)
	if err != nil {
		return err
	}
	if s.Backend != engine.BackendVM {
		return fmt.Errorf("%s: only for backend vm, not %s", netd.TestUDPFwdEnv, s.Backend)
	}
	if cmp.Or(s.Network, engine.NetInternet) == engine.NetClosed {
		return fmt.Errorf("%s: network mode closed has no network to relay to", netd.TestUDPFwdEnv)
	}
	ui.Warn(w, "TEST ONLY: %s: UDP ports %s on 127.0.0.1 relayed to the machine (applies when it boots)", netd.TestUDPFwdEnv, netd.FormatTestUDPFwd(ports))
	return nil
}

// startTestUDPFwd starts netd's relay of --test-udpfwd ports ("" none).
// TEST ONLY.
func startTestUDPFwd(n *netd.Net, ports string) (stop func(), err error) {
	if ports == "" {
		return func() {}, nil
	}
	ps, err := netd.ParseTestUDPFwd(ports)
	if err != nil {
		return nil, err
	}
	return n.StartTestUDPFwd(ps)
}
