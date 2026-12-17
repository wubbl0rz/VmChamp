package main

import (
	"bufio"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// fakeRules stands in for usb.RuleFile: what tests read and write.
type fakeRules struct {
	file  string
	wrote int
}

func (f *fakeRules) use(t *testing.T) {
	t.Helper()
	oldIn, oldRead, oldWrite := stdin, readSystemFile, writeSystemFile
	t.Cleanup(func() { readSystemFile, writeSystemFile, stdin = oldRead, oldWrite, oldIn })
	readSystemFile = func(p string) ([]byte, error) {
		if p != usb.RuleFile {
			t.Errorf("read %s", p)
		}
		if f.file == "" {
			return nil, fs.ErrNotExist
		}
		return []byte(f.file), nil
	}
	writeSystemFile = func(_ context.Context, p, content string) error {
		if p != usb.RuleFile {
			t.Errorf("wrote %s", p)
		}
		f.wrote++
		f.file = content
		return nil
	}
}

// saveDevices saves a project's settings picking devices.
func saveDevices(t *testing.T, key, devices string) {
	t.Helper()
	dir, err := project.SettingsDir()
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	if err == nil {
		err = (&settings.Settings{Backend: engine.BackendVM, Devices: devices}).Save(filepath.Join(dir, key+project.SettingsExt), "/p/"+key)
	}
	if err != nil {
		t.Fatal(err)
	}
}

var antDevice = usb.Device{Bus: 1, Addr: 5, Port: "1-2", Vendor: 0x0fcf, Product: 0x1009, Serial: "A1", Maker: "Dynastream Innovations", Name: "ANT USBStick2"}

// The rule is written only after a yes, only to vmchamp's file; setup
// never removes a rule, nor asks about one.
func TestAddDevices(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("a Mac installs the USB helper instead: TestAddHelper")
	}
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	h := settings.Host{USB: []usb.Device{antDevice}, USBUsable: map[string]bool{}}
	s := &settings.Settings{Name: "app", Devices: "0fcf:1009:A1"}
	f := &fakeRules{}
	f.use(t)
	answer := func(a string) { stdin = bufio.NewReader(strings.NewReader(a + "\n")) }
	var all []string
	no := func() bool { return false }

	// KEY=VALUE: never asks, never writes; the warning says what to run.
	answer("y")
	out := ui.Plain(stdoutOf(t, func() error { return addDevices(context.Background(), s, h, false, no) }))
	all = append(all, out)
	if f.wrote != 0 || !strings.Contains(out, "your user has no access to Dynastream Innovations ANT USBStick2 on this host: vmchamp setup asks to add the USB access rule, or run this:") ||
		!strings.Contains(out, "sudo install -m 0644 /dev/stdin "+usb.RuleFile) {
		t.Fatalf("KEY=VALUE: wrote %d\n%s", f.wrote, out)
	}
	answer("n")
	out = ui.Plain(stdoutOf(t, func() error { return addDevices(context.Background(), s, h, true, no) }))
	all = append(all, out)
	if f.wrote != 0 || !strings.Contains(out, "you have no access to the selected USB device yet: let sudo add a rule and activate it? [Y/n]") ||
		!strings.Contains(out, "nothing changed") {
		t.Fatalf("no: wrote %d\n%s", f.wrote, out)
	}
	answer("y")
	out = ui.Plain(stdoutOf(t, func() error { return addDevices(context.Background(), s, h, true, no) }))
	all = append(all, out)
	if f.wrote != 1 || !strings.Contains(out, "app can use the selected USB device now · a running machine gets it in a moment") {
		t.Fatalf("yes: wrote %d\n%s", f.wrote, out)
	}
	if !strings.Contains(f.file, usb.SpecRule(antDevice.Spec(), hostUserName())) {
		t.Errorf("no rule:\n%s", f.file)
	}
	// A running machine without a USB controller gets it with its next
	// start, not in a moment.
	f.file, f.wrote = "", 0
	answer("y")
	out = ui.Plain(stdoutOf(t, func() error {
		return addDevices(context.Background(), s, h, true, func() bool { return true })
	}))
	if f.wrote != 1 || strings.Contains(out, "in a moment") ||
		!strings.Contains(out, "app can use the selected USB device now · the running machine has no USB controller yet: it gets it with its next start") {
		t.Fatalf("no controller: wrote %d\n%s", f.wrote, out)
	}
	// Usable now: nothing to do, nothing asked.
	h.USBUsable["1-2"] = true
	answer("y")
	if err := addDevices(context.Background(), s, h, true, no); err != nil || f.wrote != 1 {
		t.Fatalf("again: wrote %d (%v)", f.wrote, err)
	}
	// Unpicked: setup removes nothing, asks nothing.
	s.Devices = ""
	h.USBUsable["1-2"] = false
	stdin = bufio.NewReader(strings.NewReader("")) // a question would fail
	if err := addDevices(context.Background(), s, h, true, no); err != nil || f.wrote != 1 {
		t.Fatalf("unpicked: wrote %d (%v)", f.wrote, err)
	}
	for _, w := range []string{"yours", "take back", "took back", "give"} {
		if o := strings.Join(all, ""); strings.Contains(o, w) {
			t.Errorf("%q in:\n%s", w, o)
		}
	}
}

// After setup or rm, a hint names only the rules of the project's own
// devices that no saved project picks now; a rule another project left
// unused is not mentioned, and nothing is written.
func TestUnusedHint(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	f := &fakeRules{}
	f.use(t)
	yubi := usb.Spec{Vendor: 0x1050, Product: 0x0407}
	f.file, _, _, _ = usb.UpdateRules("", hostUserName(), []usb.Spec{antDevice.Spec(), yubi}, nil)
	devs := func() []usb.Device { return []usb.Device{antDevice} }
	hint := func(old *settings.Settings) string {
		return ui.Plain(stdoutOf(t, func() error { unusedHint(old, devs); return nil }))
	}
	// Another project's setup (it never picked ant or yubi): silent.
	saveDevices(t, "other-1", "")
	if out := hint(&settings.Settings{Devices: "046d:c52b"}); out != "" {
		t.Errorf("other project: %q", out)
	}
	if out := hint(nil); out != "" {
		t.Errorf("new project: %q", out)
	}
	// rm of the project that picked ant: the hint, for ant only.
	out := hint(&settings.Settings{Devices: "0fcf:1009:A1"})
	if want := "hint: the USB access rule for Dynastream Innovations ANT USBStick2 is unused now · vmchamp self repair removes it"; !strings.Contains(out, want) || strings.Contains(out, "1050") {
		t.Errorf("rm: %q, want %q", out, want)
	}
	// Still picked by a saved project: silent.
	saveDevices(t, "ant-1", "0fcf:1009:A1")
	if out := hint(&settings.Settings{Devices: "0fcf:1009:A1"}); out != "" {
		t.Errorf("still picked: %q", out)
	}
	if f.wrote != 0 {
		t.Errorf("hint wrote %d", f.wrote)
	}
}

// self repair removes the rules no saved project picks, after its own
// question, and keeps the used ones and other users'; the file goes
// once it holds nothing.
func TestRepairUSBRules(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	f := &fakeRules{}
	f.use(t)
	yubi := usb.Spec{Vendor: 0x1050, Product: 0x0407}
	me := hostUserName()
	f.file, _, _, _ = usb.UpdateRules("", me, []usb.Spec{antDevice.Spec(), yubi}, nil)
	f.file, _, _, _ = usb.UpdateRules(f.file, "someoneelse", []usb.Spec{antDevice.Spec()}, func(usb.Spec) bool { return true })
	saveDevices(t, "yubi-1", "1050:0407")

	env := (&fakeRepair{}).env()
	env.orphans = func(context.Context) ([]orphanSet, error) { return nil, nil }
	env.leftover = func(context.Context) []check.Leftover { return nil }
	env.usbRules = unusedRules
	env.writeRules = func(ctx context.Context, c string) error { return writeSystemFile(ctx, usb.RuleFile, c) }
	env.usbDevices = func() []usb.Device { return []usb.Device{antDevice} }
	run := func(yes, interactive bool, answer string) (string, error) {
		t.Helper()
		var out strings.Builder
		err := runRepair(context.Background(), env, "/home/u", yes, interactive, bufio.NewReader(strings.NewReader(answer)), &out)
		return ui.Plain(out.String()), err
	}
	out, err := run(false, true, "n\n")
	for _, w := range []string{"usb access", "1 rule no project uses · Dynastream Innovations ANT USBStick2",
		"no project uses 1 USB device any more: let sudo remove its rule? [Y/n]",
		"kept the access rule for Dynastream Innovations ANT USBStick2"} {
		if !strings.Contains(out, w) {
			t.Errorf("no %q in:\n%s", w, out)
		}
	}
	if err != nil || f.wrote != 0 {
		t.Fatalf("n: wrote %d (%v)", f.wrote, err)
	}
	// No terminal, no --yes: an error naming --yes, nothing written.
	if _, err := run(false, false, ""); err == nil || !strings.Contains(err.Error(), "the access rule for Dynastream") || !strings.Contains(err.Error(), "--yes") || f.wrote != 0 {
		t.Fatalf("no terminal: wrote %d (%v)", f.wrote, err)
	}
	out, err = run(true, false, "")
	if err != nil || !strings.Contains(out, "removed the access rule for Dynastream Innovations ANT USBStick2") || strings.Contains(out, "let sudo") || f.wrote != 1 {
		t.Fatalf("--yes: wrote %d (%v)\n%s", f.wrote, err, out)
	}
	gs, _ := usb.ParseRules(f.file)
	var left []string
	for _, g := range gs {
		left = append(left, g.User+" "+g.Spec.String())
	}
	slices.Sort(left)
	want := []string{me + " 1050:0407", "someoneelse 0fcf:1009:A1"}
	slices.Sort(want)
	if !slices.Equal(left, want) {
		t.Errorf("left %q, want %q", left, want)
	}
	// Nothing unused: no row, nothing asked.
	if out, _ = run(false, true, ""); strings.Contains(out, "usb access") || f.wrote != 1 {
		t.Errorf("none unused: wrote %d\n%s", f.wrote, out)
	}
	// The last rule unused (and no one else's): the file goes.
	f.file, _, _, _ = usb.UpdateRules("", me, []usb.Spec{antDevice.Spec()}, nil)
	run(true, false, "")
	if f.file != "" || f.wrote != 2 {
		t.Errorf("last rule: wrote %d, file %q", f.wrote, f.file)
	}
}
