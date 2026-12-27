package main

import (
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/ui"
	"golang.org/x/sys/unix"
)

// In a terminal setup --from shows the form with the template's values,
// the title naming it; Esc saves nothing, Save saves what the form has.
func TestTemplateForm(t *testing.T) {
	_, b := templateProjects(t)
	form := func(keys ...string) string {
		m, s := openPTY(t)
		unix.IoctlSetWinsize(int(m.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 100})
		cmd := exec.Command(os.Args[0], "setup", "-m", b.Dir, "--from", "web")
		cmd.Env = append(os.Environ(), "VMCHAMP_TEST_MAIN=1", "TERM=xterm-256color")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = s, s, s
		var mu sync.Mutex
		var got strings.Builder
		go func() {
			buf := make([]byte, 4096)
			for {
				n, err := m.Read(buf)
				if err != nil {
					return
				}
				mu.Lock()
				got.Write(buf[:n])
				mu.Unlock()
			}
		}()
		text := func() string {
			mu.Lock()
			defer mu.Unlock()
			return got.String()
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		for end := time.Now().Add(20 * time.Second); !strings.Contains(text(), "Esc cancels"); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				cmd.Process.Kill()
				t.Fatalf("no form:\n%q", text())
			}
		}
		for _, k := range keys {
			m.WriteString(k)
			time.Sleep(50 * time.Millisecond)
		}
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			cmd.Process.Kill()
			t.Fatalf("the form does not end:\n%q", text())
		}
		return text()
	}
	const esc, down, right = "\x1b", "\x1b[B", "\x1b[C"
	var lines []string
	for l := range strings.Lines(form(esc)) {
		lines = append(lines, ui.Plain(l))
	}
	wantSaid(t, "the form", strings.Join(lines, "\n"), "proposed settings from template web · network filtered, 2 rules", "build", "cancelled, nothing saved")
	if s, _ := settingsOf(b); s != nil || rulesFileText(t, b) != "" {
		t.Fatal("Esc saved")
	}
	// Down to the buttons, the last one is Save.
	var keys []string
	for range 16 {
		keys = append(keys, down)
	}
	out := form(append(keys, right, "\r")...)
	s, err := settingsOf(b)
	if err != nil || s == nil || s.Template != "web" || s.Features != "build" {
		t.Fatalf("Save: %+v %v\n%q", s, err, out)
	}
	if got := rulesFileText(t, b); !strings.HasSuffix(got, webRules) {
		t.Errorf("rules:\n%s", got)
	}
}
