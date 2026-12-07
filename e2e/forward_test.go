//go:build vmlive

package e2e

import (
	"bufio"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// forwardComp runs vmchamp-forward's bash completion in m for line (as
// typed, cursor at its end), as bash-completion loads it: its words,
// sorted.
func forwardComp(t *testing.T, m *machine, line string) []string {
	t.Helper()
	// A reply line each; after --stop, with more than one, each is
	// described ("<hostport>  (to the machine's port <port>)", a list
	// bash shows, never inserts): the word is its first field.
	var w []string
	for _, l := range forwardCompLines(t, m, line) {
		w = append(w, strings.Fields(l)[0])
	}
	slices.Sort(w)
	return w
}

// forwardCompLines is the completion's reply lines as they are, sorted.
func forwardCompLines(t *testing.T, m *machine, line string) []string {
	t.Helper()
	cmd := `. /usr/share/bash-completion/bash_completion 2>/dev/null
complete -p vmchamp-forward >/dev/null 2>&1 ||
	{ _comp_load vmchamp-forward || __load_completion vmchamp-forward || _completion_loader vmchamp-forward; } >/dev/null 2>&1
f=$(complete -p vmchamp-forward 2>/dev/null) || { echo "no completion loaded"; exit 1; }
f=${f#*-F } f=${f%% *}
COMP_LINE='` + line + `' COMP_POINT=${#COMP_LINE}
"$f" vmchamp-forward 2>&1 && printf '%s\n' "${COMPREPLY[@]}"`
	out, err := m.ssh(t, sshTimeout, "bash -c "+shq.Quote(cmd))
	if err != nil {
		t.Errorf("completion of %q: %v\n%s", line, err, indent(out))
	}
	var ls []string
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) != "" {
			ls = append(ls, strings.TrimRight(l, " "))
		}
	}
	slices.Sort(ls)
	return ls
}

// hostFree is a port of the host's 127.0.0.1 that was free a moment ago.
func hostFree(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

// reach dials the host's localhost:port: the line the machine's server
// answers, "" if nothing does.
func reach(port string) string {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, 3*time.Second)
	if err != nil {
		return ""
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	l, _ := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSpace(l)
}

// portForwards: two forwards in one vmchamp-forward reach the machine's
// servers from the host; a taken host port among them forwards none;
// --stop ends two at once; the completion offers the listening ports
// not forwarded yet, and after --stop the forwarded host ports.
func portForwards(t *testing.T, m *machine) {
	out, err := m.ssh(t, sshTimeout, `nohup /work/probe serve 600 8080 1234 </dev/null >/tmp/serve.out 2>&1 &
echo $! >/tmp/serve.pid
for i in $(seq 50); do grep -q listening /tmp/serve.out && break; sleep 0.1; done; cat /tmp/serve.out`)
	if err != nil || !strings.Contains(out, "listening") {
		t.Fatalf("probe serve: %v\n%s", err, indent(out))
	}
	t.Cleanup(func() { m.ssh(t, sshTimeout, `kill "$(cat /tmp/serve.pid)"`) })
	if got := forwardComp(t, m, "vmchamp-forward "); !slices.Contains(got, "8080") || !slices.Contains(got, "1234") {
		t.Errorf("completion of the ports: %q, want 8080 and 1234 in it", got)
	}

	h1, h2, h3 := hostFree(t), hostFree(t), hostFree(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	ht := strconv.Itoa(taken.Addr().(*net.TCPAddr).Port)

	// All or none: h3 is free, ht taken: nothing forwarded.
	out, err = m.ssh(t, sshTimeout, "vmchamp-forward "+h3+":8080 "+ht+":1234")
	// Refused (exit 1) naming the taken port; h3 below not forwarded.
	wantFailed(t, "forward with a taken port", out, err, 1, "localhost:"+ht, "taken")
	if l := reach(h3); l != "" {
		t.Errorf("localhost:%s forwarded (%q), though one of its request was taken", h3, l)
	}

	t0 := time.Now()
	// Each at the machine's own *.localhost (audit B2).
	url := "http://" + bridge.LocalHost(m.name) + ":"
	if out, err := m.ssh(t, sshTimeout, "vmchamp-forward "+h1+":8080 "+h2+":1234"); err != nil || !hasWords(out, url+h1, url+h2) {
		t.Fatalf("vmchamp-forward %s:8080 %s:1234: %v\n%s", h1, h2, err, indent(out))
	}
	t.Logf("two forwards up in %v", time.Since(t0).Round(time.Millisecond))
	if l := reach(h1); l != "port 8080" {
		t.Errorf("localhost:%s: %q, want port 8080", h1, l)
	}
	if l := reach(h2); l != "port 1234" {
		t.Errorf("localhost:%s: %q, want port 1234", h2, l)
	}
	want := []string{h1 + ":8080", h2 + ":1234"}
	if out, err := m.ssh(t, sshTimeout, "vmchamp-forward --list"); err != nil {
		t.Errorf("--list: %v\n%s", err, indent(out))
	} else if got := strings.Fields(out); !sameSet(got, want) {
		t.Errorf("--list: %q, want %q", got, want)
	}
	hs := []string{h1, h2}
	slices.Sort(hs)
	if got := forwardComp(t, m, "vmchamp-forward --stop "); !slices.Equal(got, hs) {
		t.Errorf("completion of --stop: %q, want %q", got, hs)
	}
	// Two fit: each described with the machine's port it reaches.
	lines := forwardCompLines(t, m, "vmchamp-forward --stop ")
	for _, w := range [][2]string{{h1, "8080"}, {h2, "1234"}} {
		if !slices.ContainsFunc(lines, func(l string) bool {
			f := strings.Fields(l)
			return len(f) > 1 && f[0] == w[0] && hasWords(strings.Join(f[1:], " "), w[1])
		}) {
			t.Errorf("completion lines of --stop: %q, want %s described with port %s", lines, w[0], w[1])
		}
	}
	if got := forwardComp(t, m, "vmchamp-forward --stop "+h1+" "); !slices.Equal(got, []string{h2}) {
		t.Errorf("completion of --stop %s: %q, want %q", h1, got, h2)
	}
	if got := forwardComp(t, m, "vmchamp-forward "); slices.Contains(got, "8080") || slices.Contains(got, "1234") {
		t.Errorf("completion of the ports: %q, offers a forwarded one", got)
	}

	if out, err := m.ssh(t, sshTimeout, "vmchamp-forward --stop "+h1+" "+h2); err != nil || out != "" {
		t.Errorf("--stop %s %s: %v\n%s", h1, h2, err, indent(out))
	}
	if l1, l2 := reach(h1), reach(h2); l1 != "" || l2 != "" {
		t.Errorf("still forwarded after --stop: %q %q", l1, l2)
	}
	if out, err := m.ssh(t, sshTimeout, "vmchamp-forward --list"); err != nil || strings.TrimSpace(out) != "" {
		t.Errorf("--list after --stop: %v\n%s", err, indent(out))
	}
	if got := forwardComp(t, m, "vmchamp-forward --stop "); len(got) != 0 {
		t.Errorf("completion of --stop without forwards: %q", got)
	}
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
