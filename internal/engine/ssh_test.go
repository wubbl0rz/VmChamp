package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	docker "github.com/fsouza/go-dockerclient"
)

func TestRouteOf(t *testing.T) {
	port := []PortMapping{{Guest: 22, Host: 40022, Protocol: "tcp"}}
	filtered := map[string]string{SettingLabel("network"): NetFiltered}
	closed := map[string]string{SettingLabel("network"): NetClosed}
	all := map[string]string{SettingLabel("network"): NetAll}
	for _, c := range []struct {
		name string
		m    Machine
		want sshRoute
	}{
		{"vm with port", Machine{Backend: BackendVM, PortMappings: port, Labels: all}, sshTCP},
		{"vm closed over vsock", Machine{Backend: BackendVM, Vsock: true, Labels: closed}, sshVsock},
		{"vm stopped", Machine{Backend: BackendVM, Labels: filtered}, sshNone},
		{"docker all", Machine{Backend: BackendContainer, PortMappings: port, Labels: all}, sshTCP},
		{"docker stopped", Machine{Backend: BackendContainer, Labels: all}, sshNone},
		{"docker filtered", Machine{Backend: BackendContainer, PortMappings: port, Labels: filtered}, sshTCP},
		{"docker filtered, netd down", Machine{Backend: BackendContainer, Labels: filtered}, sshNone},
		{"docker closed", Machine{Backend: BackendContainer, Labels: closed}, sshExec},
	} {
		if got := routeOf(&c.m); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
		if c.m.HasSSH() != (c.want != sshNone) {
			t.Errorf("%s: HasSSH %v", c.name, c.m.HasSSH())
		}
	}
	if _, err := DialSSH(context.Background(), &Machine{Name: "x"}); err == nil {
		t.Error("DialSSH without a way: no error")
	}
}

// listen serves banner on a local port; "" accepts and says nothing.
func listen(t *testing.T, banner string) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Write([]byte(banner))
			go func() { time.Sleep(5 * time.Second); c.Close() }()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func portMachine(port int) *Machine {
	return &Machine{Name: "m", State: "running", PortMappings: []PortMapping{{Guest: 22, Host: port}}}
}

func TestSSHUp(t *testing.T) {
	ctx := context.Background()
	if err := SSHUp(ctx, portMachine(listen(t, "SSH-2.0-OpenSSH_9.6\r\n")), time.Second); err != nil {
		t.Errorf("sshd: %v", err)
	}
	start := time.Now()
	if err := SSHUp(ctx, portMachine(listen(t, "")), 50*time.Millisecond); err == nil || time.Since(start) > 2*time.Second {
		t.Errorf("silent port: %v after %v", err, time.Since(start))
	}
	if err := SSHUp(ctx, portMachine(listen(t, "HTTP/1.1 400\r\n")), time.Second); err == nil {
		t.Error("not sshd: no error")
	}
}

func TestWaitSSH(t *testing.T) {
	defer func(p, try time.Duration) { waitSSHPoll, waitSSHTry = p, try }(waitSSHPoll, waitSSHTry)
	waitSSHPoll, waitSSHTry = 10*time.Millisecond, 50*time.Millisecond
	// sshd comes up only after a while: until then the port takes
	// connections and closes them (a forward with nothing behind it).
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for n := 0; ; n++ {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if n >= 3 {
				c.Write([]byte("SSH-2.0-x\r\n"))
			}
			c.Close()
		}
	}()
	if err := WaitSSH(context.Background(), portMachine(l.Addr().(*net.TCPAddr).Port), 10*time.Second); err != nil {
		t.Errorf("WaitSSH: %v", err)
	}
	if err := WaitSSH(context.Background(), portMachine(listen(t, "")), 100*time.Millisecond); err == nil || !strings.Contains(err.Error(), "did not answer ssh within") {
		t.Errorf("silent: %v", err)
	}
}

func TestHeadBuffer(t *testing.T) {
	var h HeadBuffer
	h.Write([]byte("\nMissing privilege separation directory: /run/sshd\nmore\n"))
	if got := h.firstLine(); got != "Missing privilege separation directory: /run/sshd" {
		t.Errorf("firstLine %q", got)
	}
	h.Write(make([]byte, 10000))
	if h.b.Len() > 4096 {
		t.Errorf("kept %d bytes", h.b.Len())
	}
	h.stop()
	h.Write([]byte("x"))
	if h.firstLine() != "" {
		t.Error("kept after stop")
	}
	big := HeadBuffer{Max: 10}
	if k, err := big.Write([]byte("0123456789abc")); k != 13 || err != nil {
		t.Errorf("wrote %d, %v", k, err)
	}
	big.Write([]byte("more"))
	if got := big.String(); got != "0123456789" {
		t.Errorf("kept %q", got)
	}
}

func TestExecError(t *testing.T) {
	other := errors.New("boom")
	for _, c := range []struct {
		err, want error
	}{
		{&docker.NoSuchContainer{ID: "vmchamp-app"}, ErrNoContainer},
		{&docker.Error{Status: http.StatusConflict, Message: "container d9ac is not running"}, ErrNotRunning},
		{fmt.Errorf("wrapped: %w", &docker.Error{Status: http.StatusConflict}), ErrNotRunning},
		{&docker.Error{Status: http.StatusInternalServerError}, nil},
		{other, other},
	} {
		got := execError(c.err)
		if c.want == nil {
			if got != c.err {
				t.Errorf("%v: got %v, want it unchanged", c.err, got)
			}
		} else if got != c.want {
			t.Errorf("%v: got %v, want %v", c.err, got, c.want)
		}
	}
}
