//go:build vmlive

package e2e

import (
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// machineState is what vmchamp unattended status says of a machine.
type machineState struct {
	Name     string   `json:"name"`
	Backend  string   `json:"backend"`
	State    string   `json:"state"`
	Network  string   `json:"network"`
	Outdated []string `json:"outdated"`
	Resize   []string `json:"resize"`
	Settings bool     `json:"settings"`
	Distro   string   `json:"distro"`
	// NewerBase: a newer base is ready (vmchamp self rebuild); start
	// asks unless snoozed.
	NewerBase        bool `json:"newer_base"`
	NewerBaseSnoozed bool `json:"newer_base_snoozed"`
	// MadeByNewer: the downgrade guard's (made by a newer vmchamp).
	MadeByNewer *struct {
		By      string `json:"by"`
		Kind    string `json:"kind"`
		Rev     int    `json:"rev"`
		ThisRev int    `json:"this_rev"`
		Fix     string `json:"fix"`
	} `json:"made_by_newer"`
	// NetworkTimed: a timed switch (vmchamp network --for) in force.
	NetworkTimed *struct {
		Mode  string `json:"mode"`
		Until string `json:"until"`
		Then  string `json:"then"`
	} `json:"network_timed"`
	Error *struct {
		Engine  string `json:"engine"`
		Message string `json:"message"`
	} `json:"error"`
	SSH struct {
		Aliases []string `json:"aliases"`
		Port    int      `json:"port"`
	} `json:"ssh"`
	Paths map[string]string `json:"paths"`
}

// parseState parses vmchamp unattended status's output.
func parseState(t testing.TB, m *machine, out string) machineState {
	t.Helper()
	var st machineState
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("%s: unattended status is no JSON: %v\n%s", m.name, err, indent(out))
	}
	return st
}

// state is vmchamp unattended status of m; ok false if it failed.
func (m *machine) state(t testing.TB) (machineState, bool) {
	t.Helper()
	out, err := m.run(t, cmdTimeout, "unattended", "status")
	if err != nil {
		return machineState{}, false
	}
	return parseState(t, m, out), true
}

// checkState checks the unattended status st of the running m.
func checkState(t testing.TB, m *machine, st machineState) {
	t.Helper()
	wantBackend := m.engineBackend()
	if st.Name != m.name || st.State != "running" || st.Backend != wantBackend || len(st.SSH.Aliases) == 0 || st.SSH.Aliases[0] != m.alias() || st.Paths["settings"] != m.settingsFile() {
		t.Errorf("%s: unattended status %+v", m.name, st)
	}
}

// hostReaches tells whether the host connects to 127.0.0.1:port.
func hostReaches(port int) bool {
	c, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// sshPortDenied: a (network all, or filtered with a rule for host) does
// not reach the ssh forward on port through the host alias, and its
// netd logs the refusal; false (no error) if the forward stopped
// meanwhile (stillThere), so it says nothing.
func sshPortDenied(t *testing.T, a *machine, alias string, port int, stillThere func() bool) bool {
	t.Helper()
	target := alias + ":" + strconv.Itoa(port)
	// The netd log key and the reason's keyword (no refusal record:
	// not a rule's, and network all keeps none).
	line := regexp.MustCompile("deny tcp " + regexp.QuoteMeta(target) + ": .*forward")
	mark := a.bridgeMark()
	if out, ok := probeTCP(t, a, target); ok {
		if !stillThere() {
			return false
		}
		t.Errorf("%s reaches the ssh forward %s through the host alias: %s", a.name, target, out)
		return true
	}
	found := false
	end := time.Now().Add(30 * time.Second)
	for !found && time.Now().Before(end) {
		found = line.MatchString(a.bridgeSince(mark))
		if !found {
			time.Sleep(500 * time.Millisecond)
		}
	}
	if !found {
		if !stillThere() {
			return false
		}
		t.Errorf("%s: the bridge log lacks %s:\n%s", a.name, line, indent(tail(a.bridgeSince(mark), 20)))
	}
	return true
}

// sshPortChecks: a, in network all, reaches the host's loopback through
// the host alias, but no ssh forward of a vmchamp machine there: not
// its own, not another's of this run that runs now (those that do,
// with their ssh port answering on the host); nor a port of a
// vmchamp-forward, its own or another machine's (audit LV-1:
// TestBridgeAudit has another machine's).
func sshPortChecks(t *testing.T, a *machine) {
	_, alias := netdNet(t, a)
	if alias == "" {
		t.Fatalf("%s: no host alias", a.name)
	}
	own, ok := a.state(t)
	if !ok || own.SSH.Port == 0 {
		t.Fatalf("%s: no ssh port in unattended status: %+v", a.name, own)
	}
	checkState(t, a, own)
	if !hostReaches(own.SSH.Port) {
		t.Fatalf("%s: the host does not reach its ssh forward 127.0.0.1:%d", a.name, own.SSH.Port)
	}
	sshPortDenied(t, a, alias, own.SSH.Port, func() bool { return true })

	live.mu.Lock()
	var others []*machine
	for _, o := range live.machines {
		if o != a {
			others = append(others, o)
		}
	}
	live.mu.Unlock()
	var checked []string
	for _, b := range others {
		st, ok := b.state(t)
		if !ok || st.State != "running" || st.SSH.Port == 0 || !hostReaches(st.SSH.Port) {
			continue
		}
		port := st.SSH.Port
		if sshPortDenied(t, a, alias, port, func() bool { return hostReaches(port) }) {
			checked = append(checked, fmt.Sprintf("%s (%s, %d)", b.name, st.Backend, port))
		}
	}
	t.Logf("%s: other machines' ssh forwards refused: %d %v", a.name, len(checked), checked)

	// A port of vmchamp-forward, a forward of the bridge (ssh -L), not
	// netd's: claimed in the same registry, refused too.
	hp := freeHostPort(t)
	// HOST:GUEST, one forward (two bare ports were two forwards, 8022
	// left open after the check).
	if out, err := a.ssh(t, sshTimeout, fmt.Sprintf("vmchamp-forward %d:8022", hp)); err != nil {
		t.Fatalf("%s: vmchamp-forward %d:8022: %v\n%s", a.name, hp, err, indent(out))
	}
	// Stopped again: later checks of a's forwards (port-forward) see
	// none of this one.
	defer func() {
		if out, err := a.ssh(t, sshTimeout, fmt.Sprintf("vmchamp-forward --stop %d", hp)); err != nil {
			t.Errorf("%s: vmchamp-forward --stop %d: %v\n%s", a.name, hp, err, indent(out))
		}
	}()
	waitUntil(t, 30*time.Second, "the forward listens on the host", func() (bool, string) {
		return hostReaches(hp), "127.0.0.1:" + strconv.Itoa(hp)
	})
	sshPortDenied(t, a, alias, hp, func() bool { return true })
}

// freeHostPort is a port free on the host's 127.0.0.1 for now.
func freeHostPort(t testing.TB) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}
