package check

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

func machine(name, state, dir string, port int, labels ...string) engine.Machine {
	m := engine.Machine{Name: name, State: state, Labels: map[string]string{}}
	if dir != "" {
		m.Labels[engine.ProjectLabel] = dir
	}
	for i := 0; i+1 < len(labels); i += 2 {
		m.Labels[labels[i]] = labels[i+1]
	}
	if port != 0 {
		m.PortMappings = []engine.PortMapping{{Guest: 22, Host: port, Protocol: "tcp"}}
	}
	return m
}

func TestMachinesSection(t *testing.T) {
	ms := []engine.Machine{
		machine("vmchamp-web", "running", "/src/web", 2201, engine.SettingLabel("cpus"), "4", engine.SettingLabel("memory"), "8192"),
		machine("vmchamp-api", "running", "/src/api", 2202, engine.SettingLabel("memory"), "1500"),
		machine("vmchamp-gone", "stopped", "/src/my gone", 2203),
		machine("vmchamp-odd", "stopped", "", 0),
		machine("vmchamp-tmp", "running", "", 2204, engine.ScratchLabel, "true"),
		machine("vmchamp-shut", "running", "/src/shut", 0),
		machine("vmchamp-inet", "running", "/src/inet", 0, engine.SettingLabel("network"), engine.NetInternet),
		machine("vmchamp-full", "io-error", "/src/full", 2205),
		machine("vmchamp-crash", "internal-error", "/src/crash", 2206),
	}
	// vm machines QEMU halted: the disk of the host was full, an error of its own.
	ms[7].Backend, ms[8].Backend = engine.BackendVM, engine.BackendVM
	// A vm machine in network closed whose vsock device is gone.
	ms[5].Backend, ms[5].Vsock, ms[5].VsockDown = engine.BackendVM, true, true
	// A container in network internet whose netd is gone.
	ms[6].Backend, ms[6].NetdDown = engine.BackendContainer, true
	lost := machine("vmchamp-lost", "running", "/src/lost", 0)
	lost.Backend, lost.NetdDown, lost.NetdLost = engine.BackendVM, true, true
	if it, ok := machineProblem(&lost, probes{dirExists: func(string) bool { return true }}); !ok || it.Hint != "vmchamp stop -m /src/lost && vmchamp start -m /src/lost" {
		t.Errorf("a vm that takes no new netd: %+v", it)
	}
	full := machine("vmchamp-files", "running", "/src/files", 0)
	full.Backend, full.FullShares = engine.BackendVM, []string{"/work", "/home/max"}
	if it, ok := machineProblem(&full, probes{dirExists: func(string) bool { return true }}); !ok || it.Status != Warn ||
		it.Detail != "had too many files of the host open in /work, /home/max · programs there get \"Too many open files in system\"" ||
		it.Hint != "vmchamp stop -m /src/files && vmchamp start -m /src/files · if it goes on" {
		t.Errorf("a share out of open files: %+v", it)
	}
	pr := probes{
		dirExists: func(d string) bool { return d != "/src/my gone" },
		sshUp:     map[string]bool{"vmchamp-web": true, "vmchamp-api": false, "vmchamp-tmp": false},
	}
	s := machinesSection(ms, nil, pr)
	want := []struct {
		label  string
		status Status
		text   string // Brief for Info, else Detail
		hint   string
	}{
		{"machines", Info, "9 machines, 5 running", ""},
		{"api", Warn, "ssh does not answer · it may still be booting", "vmchamp stop -m /src/api && vmchamp start -m /src/api"},
		{"crash", Warn, "does not run · it is internal-error", "vmchamp stop -m /src/crash && vmchamp start -m /src/crash"},
		{"full", Warn, "does not run · QEMU paused it, a disk could not be written (is the disk of the host full?)", "vmchamp start -m /src/full · continues it once the host has space again; vmchamp stop -m /src/full ends it"},
		{"gone", Warn, "project directory gone · /src/my gone", "vmchamp move --relink -m gone · in its new directory takes it over; vmchamp rm -m gone removes it"},
		{"inet", Warn, "its network helper stopped · it has no network, ssh cannot reach it", "vmchamp start -m /src/inet · starts it again"},
		{"odd", Warn, "not made by this vmchamp", "vmchamp rm -m odd · removes it"},
		{"shut", Warn, "a helper (vhost-device-vsock) stopped · ssh cannot reach the machine", "vmchamp start -m /src/shut · starts it again"},
		{"tmp", Warn, "ssh does not answer · it may still be booting", "vmchamp stop -m tmp && vmchamp start -m tmp"},
	}
	if len(s.Items) != len(want) {
		t.Fatalf("got %+v", s.Items)
	}
	for i, w := range want {
		it := s.Items[i]
		text := it.Detail
		if it.Status == Info {
			text = it.Brief
		}
		if it.Label != w.label || it.Status != w.status || text != w.text || !strings.HasPrefix(it.Hint, w.hint) || (w.hint == "") != (it.Hint == "") {
			t.Errorf("got  %+v\nwant %+v", it, w)
		}
	}
	// The input is not reordered.
	if ms[0].Name != "vmchamp-web" {
		t.Error("ms sorted in place")
	}
}

func TestMachinesSectionErrors(t *testing.T) {
	s := machinesSection(nil, errors.New("listing the vm machines:\n  permission denied"), probes{})
	if len(s.Items) != 1 || s.Items[0].Status != Fail || s.Items[0].Detail != "listing the vm machines: permission denied" || s.Items[0].Hint != "" {
		t.Errorf("error: %+v", s.Items)
	}
	s = machinesSection(nil, nil, probes{})
	if len(s.Items) != 1 || s.Items[0].Brief != "no machines" {
		t.Errorf("empty: %+v", s.Items)
	}
	// Containers count.
	cs := []engine.Machine{{Name: "vmchamp-c", State: "stopped", Backend: engine.BackendContainer, Labels: map[string]string{engine.ScratchLabel: "true"}}}
	s = machinesSection(cs, nil, probes{})
	if len(s.Items) != 1 || s.Items[0].Brief != "1 machine, 0 running" {
		t.Errorf("containers: %+v", s.Items)
	}
}

func TestDialAll(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	up := l.Addr().(*net.TCPAddr).Port
	l2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := l2.Addr().(*net.TCPAddr).Port
	l2.Close()
	ms := []engine.Machine{
		machine("a", "running", "/a", up),
		machine("b", "running", "/b", down),
		machine("c", "stopped", "/c", 1),
	}
	start := time.Now()
	got := dialAll(ms, time.Second)
	if !got["a"] || got["b"] || len(got) != 2 || time.Since(start) > 2*time.Second {
		t.Errorf("got %v after %v", got, time.Since(start))
	}
}
