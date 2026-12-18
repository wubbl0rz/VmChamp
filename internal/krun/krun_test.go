package krun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func good() Spec {
	return Spec{CPUs: 2, MemMiB: 512, Kernel: "/k", Initrd: "/i", Disks: []Disk{{Path: "/d", Qcow2: true, Serial: "root"}},
		Net: "/r/net.sock", Shares: []Share{{Tag: "work", Dir: "/w"}, {Tag: "ro", Dir: "/w", ReadOnly: true}},
		Vsock: []VsockPort{{22, "/r/22.sock"}}, ConsoleSocket: "/r/con.sock", PidFile: "/r/pid", Control: "/r/ctl.sock"}
}

func TestSpecCheck(t *testing.T) {
	if err := good().Check(); err != nil {
		t.Fatal(err)
	}
	for want, change := range map[string]func(*Spec){
		"0 CPUs":                 func(s *Spec) { s.CPUs = 0 },
		"256 CPUs":               func(s *Spec) { s.CPUs = 256 },
		"1 MiB":                  func(s *Spec) { s.MemMiB = 1 },
		"no disk":                func(s *Spec) { s.Disks = nil },
		"kernel: not":            func(s *Spec) { s.Kernel = "vmlinuz" },
		"initrd: not":            func(s *Spec) { s.Initrd = "" },
		"disk: not":              func(s *Spec) { s.Disks[0].Path = "d" },
		"bad serial":             func(s *Spec) { s.Disks[0].Serial = "a\x00" },
		"command line has a NUL": func(s *Spec) { s.Cmdline = "a\x00b" },
		"not both":               func(s *Spec) { s.ConsoleFile = "/c" },
		"a console socket or":    func(s *Spec) { s.ConsoleSocket = "" },
		"share: not":             func(s *Spec) { s.Shares[0].Dir = "." },
		`bad tag "ro"`:           func(s *Spec) { s.Shares[0].Tag = "ro" },
		`bad tag ""`:             func(s *Spec) { s.Shares[0].Tag = "" },
		"vsock port 0":           func(s *Spec) { s.Vsock[0].Port = 0 },
		"vsock port 22":          func(s *Spec) { s.Vsock = append(s.Vsock, s.Vsock[0]) },
		"longer than 103 bytes":  func(s *Spec) { s.Control = "/" + strings.Repeat("a", 103) },
	} {
		s := good()
		change(&s)
		if err := s.Check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestReadSpec(t *testing.T) {
	b, _ := json.Marshal(good())
	if s, err := ReadSpec(strings.NewReader(string(b))); err != nil || !reflect.DeepEqual(s.Disks[0], good().Disks[0]) || s.Vsock[0] != good().Vsock[0] {
		t.Errorf("%+v, %v", s, err)
	}
	for _, bad := range []string{"", "{", `{"CPUs":1}`, strings.Replace(string(b), `"Net"`, `"Nett"`, 1)} {
		if _, err := ReadSpec(strings.NewReader(bad)); err == nil {
			t.Errorf("%.40q read", bad)
		}
	}
}

func TestControl(t *testing.T) {
	dir, err := os.MkdirTemp("", "krun") // short: a socket
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "c")
	os.WriteFile(path, nil, 0o644) // a stale one
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket: %v, %v", fi.Mode(), err)
	}
	quit := make(chan bool, 1)
	want := Stats{CPU: time.Second, MemBytes: 1 << 30}
	done := make(chan error)
	go func() {
		done <- Serve(l, Handler{
			Powerdown: func() error { return errors.New("no button") },
			Quit:      func() { quit <- true },
			Stats:     func() (Stats, error) { return want, nil },
		})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := Do(ctx, path, ReqStatus); err != nil {
		t.Errorf("status: %v", err)
	}
	if st, err := Do(ctx, path, ReqStats); err != nil || st != want {
		t.Errorf("stats: %+v, %v", st, err)
	}
	if _, err := Do(ctx, path, ReqPowerdown); err == nil || !strings.Contains(err.Error(), "no button") {
		t.Errorf("powerdown: %v", err)
	}
	if _, err := Do(ctx, path, "nope"); err == nil || !strings.Contains(err.Error(), "unknown request") {
		t.Errorf("nope: %v", err)
	}
	if _, err := Do(ctx, path, ReqQuit); err != nil || !<-quit {
		t.Errorf("quit: %v", err)
	}
	l.Close()
	if err := <-done; err != nil {
		t.Errorf("serve: %v", err)
	}
	if _, err := Do(ctx, path, ReqStatus); err == nil {
		t.Error("an answer from a closed socket")
	}
}

// A client gives up when its context ends, though the server hangs.
func TestControlHangs(t *testing.T) {
	dir, err := os.MkdirTemp("", "krun")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := Listen(filepath.Join(dir, "c"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Do(ctx, filepath.Join(dir, "c"), ReqStatus); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
}

// The recorded bundle (tools/vmassets-darwin) was built from this source:
// vmchamp and its helper must speak the same Spec. The sum is source-sum.sh's.
func TestKrunRecorded(t *testing.T) {
	root := filepath.Join("..", "..")
	var files []string
	for _, g := range []string{"cmd/vmchamp-krun/*.go", "internal/krun/*.go"} {
		m, err := filepath.Glob(filepath.Join(root, g))
		if err != nil || len(m) == 0 {
			t.Fatalf("%s: %d files, %v", g, len(m), err)
		}
		files = append(files, m...)
	}
	files = slices.DeleteFunc(files, func(f string) bool { return strings.HasSuffix(f, "_test.go") })
	slices.Sort(files)
	files = append(files, filepath.Join(root, "tools/vmassets-darwin/entitlements.plist"))
	patches, _ := filepath.Glob(filepath.Join(root, "tools/vmassets-darwin/patches/*.patch"))
	imago, _ := filepath.Glob(filepath.Join(root, "tools/vmassets-darwin/patches/imago/*.patch"))
	patches = append(patches, imago...)
	slices.Sort(patches) // as source-sum.sh's LC_ALL=C sort
	files = append(files, patches...)
	h := sha256.New()
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, f)
		fmt.Fprintf(h, "%s\n%s", filepath.ToSlash(rel), b)
	}
	want := "vmchamp-krun source sha256:" + hex.EncodeToString(h.Sum(nil))
	rec, err := os.ReadFile(filepath.Join(root, "tools/vmassets-darwin/vmassets-darwin-arm64.versions"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Split(string(rec), "\n"), want) {
		t.Errorf("the recorded bundle is older than its source (%s): on a Mac, VMASSETS_BUILD=1 VMASSETS_UPDATE=1 ./build.sh", want)
	}
}
