package engine

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func TestAptStatus(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"dlstatus:12:34.5678:Retrieving file 12 of 87", "35% Retrieving file 12 of 87"},
		{"pmstatus:gcc-14:61.2000:Installing gcc-14 (amd64)", "61% Installing gcc-14 (amd64)"},
		{"pmstatus:libc6:amd64:12.5:Configuring libc6:amd64", "12% Configuring libc6:amd64"},
		{"pmstatus:dpkg-exec:0:Running dpkg", "0% Running dpkg"},
	} {
		got, ok := aptStatus(c.in)
		if !ok || got != c.want {
			t.Errorf("aptStatus(%q) = %q, %v; want %q", c.in, got, ok, c.want)
		}
	}
	for _, in := range []string{"Get:1 http://deb.debian.org trixie InRelease", "pmerror:foo:12:broken", "dlstatus:x"} {
		if _, ok := aptStatus(in); ok {
			t.Errorf("aptStatus(%q) took it as status", in)
		}
	}
}

// What a RUN step prints: the markers and apt's status set the title and
// phase and are not output; the rest is, and all of it goes to the log.
func TestProgressLines(t *testing.T) {
	var log bytes.Buffer
	p := newProgress(nil, true, &log, "/x/build.log")
	p.start("RUN echo hi && apt-get install foo")
	if p.title != "echo hi && apt-get install foo" {
		t.Errorf("title without a marker: %q", p.title)
	}
	p.start("RUN set -e; echo '" + plan.StepMarker + "ssh and boot'; umask 022")
	if p.title != "ssh and boot" {
		t.Errorf("title from the instruction's marker: %q", p.title)
	}
	w := p.writer(false)
	in := plan.StepMarker + "base packages\n" + plan.PhaseMarker + "install\r" +
		"pmstatus:foo:50:Installing foo\nSetting up foo ...\nlast"
	w.Write([]byte(in))
	w.flush()
	if p.title != "base packages" || p.phase != "install" {
		t.Errorf("title %q, phase %q", p.title, p.phase)
	}
	if got := strings.Join(p.tail, "|"); got != "Setting up foo ...|last" {
		t.Errorf("tail %q", got)
	}
	if !p.apt {
		t.Error("apt's status must keep its own lines off the progress line")
	}
	if log.String() != in {
		t.Errorf("log %q, want %q", log.String(), in)
	}
	err := p.fail(errors.New("running 'echo hi && apt-get install foo' failed with exit code 100"))
	if want := "build step base packages failed with exit code 100 (whole output: /x/build.log)"; err.Error() != want {
		t.Errorf("error %q, want %q", err, want)
	}
}

// The spinner says that the image is being built, not only the step's name,
// and no step claims a container of its own: one runs them all.
func TestProgressSpinner(t *testing.T) {
	var screen bytes.Buffer
	sp := ui.NewSpinner(&screen)
	defer sp.Stop()
	p := newProgress(sp, false, nil, "")
	p.start("RUN set -e; echo '" + plan.StepMarker + "ssh and boot'; umask 022")
	if got := screen.String(); !strings.Contains(got, "building the image: ssh and boot") || strings.Contains(got, "container") {
		t.Errorf("the screen says %q", got)
	}
}

// A WarnMarker line of a RUN step (the guest's warning, such as a missing
// timezone) is a warning that stays, also without a terminal, not output
// that passes with the spinner.
func TestProgressWarnMarker(t *testing.T) {
	var log, out bytes.Buffer
	p := newProgress(nil, false, &log, "")
	p.out = &out
	p.start("RUN x")
	w := p.writer(true)
	w.Write([]byte(plan.WarnMarker + "Debian 13 has no timezone Mars/Olympus: the machine keeps UTC\nother\n"))
	if got := out.String(); !strings.Contains(got, "warning") || !strings.Contains(got, "Debian 13 has no timezone Mars/Olympus: the machine keeps UTC") || strings.Contains(got, plan.WarnMarker) {
		t.Errorf("shown %q, want the warning without its marker", got)
	}
	if strings.Contains(out.String(), "other") || strings.Join(p.tail, "|") != "other" {
		t.Errorf("other output: shown %q, tail %q", out.String(), p.tail)
	}
}

func TestProgressTail(t *testing.T) {
	p := newProgress(nil, true, nil, "")
	p.start("RUN x")
	for i := range tailLines + 5 {
		p.line(strings.Repeat("x", i+1), false)
	}
	if len(p.tail) != tailLines || p.tail[0] != strings.Repeat("x", 6) {
		t.Errorf("tail keeps %d lines, from %q", len(p.tail), p.tail[0])
	}
}
