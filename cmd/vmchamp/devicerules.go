package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	osuser "os/user"
	"runtime"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// ownSystemFiles are the files outside the user's home vmchamp writes
// itself (with sudo, after a question): its own, named after it.
// writeSystemFile refuses any other.
var ownSystemFiles = []string{usb.RuleFile}

// Replaced by tests.
var (
	readSystemFile  = os.ReadFile
	writeSystemFile = installSystemFile
	// runSudoWrite is sudoWrite; TestMain makes it fail, so no test
	// can ever run sudo.
	runSudoWrite = sudoWrite
)

// installSystemFile writes content to path (one of ownSystemFiles) with
// sudo, "" removes it, and has the system take it up.
func installSystemFile(ctx context.Context, path, content string) error {
	if !slices.Contains(ownSystemFiles, path) {
		return fmt.Errorf("%s does not belong to vmchamp: vmchamp writes no other system file", path)
	}
	return runSudoWrite(ctx, path, content)
}

// addDevices adds to usb.RuleFile, after setup saved s, the access rule
// for each device s picks that the user may not open on the host. Only
// from the form (ask) and after a question; KEY=VALUE only prints the
// commands. It never removes a rule: self repair removes those no
// project uses (unusedRules). noUSBYet tells whether the machine runs
// without a USB controller (runsWithoutUSB): then the devices come with
// its next start, not in a moment.
func addDevices(ctx context.Context, s *settings.Settings, h settings.Host, ask bool, noUSBYet func() bool) error {
	if runtime.GOOS == "darwin" {
		return addHelper(ctx, s, h, ask, noUSBYet)
	}
	add := settings.DevicesWithoutAccess(s, h)
	if len(add) == 0 {
		return nil
	}
	b, err := readSystemFile(usb.RuleFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out, added, _, changed := usb.UpdateRules(string(b), hostUserName(), add, func(usb.Spec) bool { return true })
	if !changed {
		return nil
	}
	titles := deviceTitles(added, h.USB)
	if !ask {
		// No question: the commands, for the user to run.
		ui.Warn(os.Stdout, "your user has no access to %s on this host: vmchamp setup asks to add the USB access rule, or run this:", titles)
		fmt.Println(ui.Cyan(usb.RuleHelp(out)))
		return nil
	}
	var models []string
	for _, sp := range added {
		if sp.Serial == "" {
			models = append(models, fmt.Sprintf("%04x:%04x", sp.Vendor, sp.Product))
		}
	}
	if len(models) > 0 {
		ui.Warn(os.Stdout, "no serial number: the rule matches every device of model %s", strings.Join(models, ", "))
	}
	who := cmp.Or(s.Name, "the machine")
	it := plural2(len(added), "it", "them")
	sel := "the selected " + plural2(len(added), "USB device", "USB devices")
	q := "you have no access to " + sel + " yet: let sudo add a rule and activate it?"
	ok, err := ui.Confirm(ctx, stdin, os.Stdout, q, true)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Println("nothing changed" + ui.Aside("the next vmchamp setup asks again"))
		return nil
	}
	if err := writeSystemFile(ctx, usb.RuleFile, out); err != nil {
		return fmt.Errorf("the USB access rule: %w", err)
	}
	when := "a running machine gets " + it + " in a moment"
	if noUSBYet() {
		when = "the running machine has no USB controller yet: it gets " + it + " with its next start"
	}
	fmt.Println(who + " can use " + sel + " now" + ui.Aside(when))
	return nil
}

// runsWithoutUSB tells whether p's machine runs without the USB
// controller (vm) or device rule (container) the setting devices need:
// it started before it had any (settings.VM's "usb").
func runsWithoutUSB(ctx context.Context, p *project.Project) bool {
	m, err := ownVM(ctx, p, io.Discard)
	return err == nil && m != nil && m.Running() && m.Labels[engine.SettingLabel("usb")] != "true"
}

// unusedHint, after setup or rm changed a project whose settings were
// old, says which access rules of old's devices no saved project picks
// any more (devs: the plugged-in devices, for their names). It never
// asks and never removes: self repair does. A rule another project left
// unused earlier is not this command's business.
func unusedHint(old *settings.Settings, devs func() []usb.Device) {
	if old == nil || old.Devices == "" {
		return
	}
	b, err := readSystemFile(usb.RuleFile)
	if err != nil {
		return
	}
	picked := old.DeviceSpecs()
	un := slices.DeleteFunc(usb.UnusedRules(string(b), hostUserName(), settings.SavedDeviceSpecs()), func(sp usb.Spec) bool {
		return !slices.Contains(picked, sp)
	})
	if len(un) == 0 {
		return
	}
	n := len(un)
	ui.Hint(os.Stdout, "the USB access %s for %s %s unused now · vmchamp self repair removes %s",
		plural2(n, "rule", "rules"), deviceTitles(un, devs()), plural2(n, "is", "are"), plural2(n, "it", "them"))
}

// unusedRules are the user's entries in usb.RuleFile no saved project
// picks, and the file's content without them ("": no file is left).
func unusedRules() (un []usb.Spec, out string, err error) {
	b, err := readSystemFile(usb.RuleFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	user := hostUserName()
	un = usb.UnusedRules(string(b), user, settings.SavedDeviceSpecs())
	if len(un) == 0 {
		return nil, "", nil
	}
	out, _, _, _ = usb.UpdateRules(string(b), user, nil, func(sp usb.Spec) bool { return !slices.Contains(un, sp) })
	if usb.NoRules(out) {
		out = ""
	}
	return un, out, nil
}

// deviceTitles names sps: a plugged-in device by its title, else the
// entry ("0fcf:1009:A1"), joined by "and".
func deviceTitles(sps []usb.Spec, devs []usb.Device) string {
	var ts []string
	for _, sp := range sps {
		t := sp.String()
		for _, d := range devs {
			if sp.Matches(d) {
				t = d.Title()
				break
			}
		}
		ts = append(ts, t)
	}
	return strings.Join(ts, " and ")
}

// pluggedUSB are the host's plugged-in USB devices, none if it cannot
// tell.
func pluggedUSB() []usb.Device {
	ds, _ := usb.Host()
	return ds
}

// hostUserName is the user's name on the host, as udev's OWNER takes it.
func hostUserName() string {
	if u, err := osuser.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}

// sudoWriteSteps are the commands sudoWrite runs with sudo: write path
// (content on stdin; mode 0644 whatever the user's umask, so vmchamp can
// read it again and self repair can take it back) or remove it, then
// have udev apply the rules.
func sudoWriteSteps(path, content string) [][]string {
	first := []string{"install", "-m", "0644", "/dev/stdin", path}
	if content == "" {
		first = []string{"rm", "-f", "--", path}
	}
	return [][]string{
		first,
		{"udevadm", "control", "--reload"},
		{"udevadm", "trigger", "--action=add", "--subsystem-match=usb"},
		{"udevadm", "settle", "--timeout=10"},
	}
}
