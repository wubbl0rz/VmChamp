package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// Security (GPU-paste): the GPU viewer gets a paste command only without
// clipboard=no; the command itself reads the settings again, takes text
// only, at most guest.PlasmaPasteMax bytes, and sends nothing otherwise.

func gpuPasteProject(t *testing.T, clip settings.Clipboard) (*project.Project, string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := &project.Project{Name: "app", Dir: t.TempDir()}
	path, err := p.SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	s := settings.Defaults(settings.DetectHost())
	s.Clipboard = clip
	if err := s.Save(path, p.Dir); err != nil {
		t.Fatal(err)
	}
	return p, path
}

func TestGPUViewerPasteArgs(t *testing.T) {
	if args := gpuViewerArgs("app", nil); slices.Contains(args, "--paste") {
		t.Errorf("no paste command: %q", args)
	}
	args := gpuViewerArgs("app", []string{"/x/vmchamp", "internal", "gpu-paste"})
	want := []string{"--fd", "3", "--title", "app", "--paste", "/x/vmchamp", "--paste", "internal", "--paste", "gpu-paste"}
	if !slices.Equal(args, want) {
		t.Errorf("args %q, want %q", args, want)
	}
	for clip, on := range map[settings.Clipboard]bool{settings.ClipboardYes: true, settings.ClipboardQuiet: true, settings.ClipboardNo: false} {
		p, path := gpuPasteProject(t, clip)
		cmd := gpuPasteCommand(p, "/c/ssh.conf", "app.vmchamp")
		if (cmd != nil) != on {
			t.Errorf("clipboard=%s: paste command %q", clip, cmd)
			continue
		}
		if on && !slices.Equal(cmd[1:], []string{"internal", "gpu-paste", path, "/c/ssh.conf", "app.vmchamp"}) {
			t.Errorf("clipboard=%s: paste command %q", clip, cmd)
		}
	}
}

func TestRunGPUPaste(t *testing.T) {
	var sent []string
	gpuPasteSSH = func(_ context.Context, conf, alias, command string, in io.Reader, _ io.Writer) error {
		b, _ := io.ReadAll(in)
		sent = append(sent, conf+" "+alias+" "+command+" "+string(b))
		return nil
	}
	t.Cleanup(func() { gpuPasteSSH, gpuPasteStdin = sshMachine, os.Stdin })
	run := func(path, text string) error {
		gpuPasteStdin = strings.NewReader(text)
		return runGPUPaste(context.Background(), []string{path, "/c/ssh.conf", "app.vmchamp"})
	}

	_, path := gpuPasteProject(t, settings.ClipboardYes)
	if err := run(path, "hällo\nwelt"); err != nil {
		t.Fatal(err)
	}
	if want := "/c/ssh.conf app.vmchamp " + guest.PlasmaCommand + " paste hällo\nwelt"; len(sent) != 1 || sent[0] != want {
		t.Fatalf("sent %q, want %q", sent, want)
	}
	sent = nil
	for name, text := range map[string]string{
		"too big":  strings.Repeat("a", guest.PlasmaPasteMax+1),
		"not text": "a\xff\xfe",
	} {
		if err := run(path, text); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := run(path, strings.Repeat("a", guest.PlasmaPasteMax)); err != nil {
		t.Errorf("exactly the limit: %v", err)
	}
	if len(sent) != 1 {
		t.Errorf("sent %d pastes, want only the one at the limit", len(sent))
	}

	// clipboard=no set after the viewer started: refused, nothing sent.
	sent = nil
	_, path = gpuPasteProject(t, settings.ClipboardNo)
	if err := run(path, "secret"); err == nil || len(sent) != 0 {
		t.Errorf("clipboard=no: err %v, sent %q", err, sent)
	}
	if err := run(filepath.Join(t.TempDir(), "missing.toml"), "secret"); err == nil || len(sent) != 0 {
		t.Errorf("no settings: err %v, sent %q", err, sent)
	}
}
