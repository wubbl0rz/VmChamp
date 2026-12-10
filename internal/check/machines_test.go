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
	}
	// A vm machine in network closed whose vsock device is gone.
	ms[5].Backend, ms[5].Vsock, ms[5].VsockDown = engine.BackendVM, true, true
	// A container in network internet whose netd is gone.
	ms[6].Backend, ms[6].NetdDown = engine.BackendContainer, true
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
		{"machines", Info, "7 machines, 5 running", ""},
		{"vmchamp-api", Warn, "sshd does not answer", "it may still be booting; if it stays so: vmchamp stop -m /src/api && vmchamp start -m /src/api"},
		{"vmchamp-gone", Warn, "project directory gone · /src/my gone", "vmchamp move --relink -m gone · in its new directory takes it over; vmchamp rm -m gone removes it"},
		{"vmchamp-inet", Warn, "its network (netd) does not run · it reaches nothing, ssh and the bridge cannot reach it", "vmchamp start -m /src/inet · starts it again"},
		{"vmchamp-odd", Warn, "not made by this vmchamp", "vmchamp rm -m odd · removes it"},
		{"vmchamp-shut", Warn, "its vsock device (vhost-device-vsock) does not run · ssh and the bridge cannot reach it", "vmchamp start -m /src/shut · starts it again"},
		{"vmchamp-tmp", Warn, "sshd does not answer", "it may still be booting; if it stays so: vmchamp stop -m tmp && vmchamp start -m tmp"},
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
	if len(s.Items) != 1 || s.Items[0].Status != Fail || s.Items[0].Detail != "listing the vm machines: permission denied" {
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
