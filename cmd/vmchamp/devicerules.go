package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	osuser "os/user"
	"slices"
	"strings"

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
		return fmt.Errorf("%s is not vmchamp's own: vmchamp writes no other system file", path)
	}
	return runSudoWrite(ctx, path, content)
}

// giveDevices keeps usb.RuleFile in step with what the user's projects
// pick, after setup saved s (or rm removed a project: s empty): a rule
// that gives the user each device s names they may not open; none of
// the user's for a device no saved project names (another VMCHAMP_DIR's
// projects are not seen here: the question lets the user keep it); no
// file once it holds nothing. Only from the form (ask) and after a
// question; KEY=VALUE and rm only print the commands.
func giveDevices(ctx context.Context, s *settings.Settings, h settings.Host, ask bool) error {
	name := s.Name
	add := settings.DevicesToGive(s, h)
	named := s.DeviceSpecs()
	for _, n := range savedNames() {
		// Peeked: settings that fail to load (a backend not here) still count.
		if b, err := os.ReadFile(n.path); err == nil {
			named = append(named, (&settings.Settings{Devices: settings.Peek(b, "devices")}).DeviceSpecs()...)
		}
	}
	user := hostUserName()
	b, err := readSystemFile(usb.RuleFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out, added, removed, changed := usb.UpdateRules(string(b), user, add, func(sp usb.Spec) bool {
		return slices.Contains(named, sp)
	})
	if !changed {
		return nil
	}
	if gs, other := usb.ParseRules(out); len(gs) == 0 && len(other) == 0 {
		out = "" // nothing left: no file
	}
	if !ask {
		// No question: the commands, for the user to run.
		if len(added) > 0 {
			ui.Warn(os.Stdout, "%s not yours on this host: vmchamp setup makes %s yours, or run this:", count(len(added), "device"), plural2(len(added), "it", "them"))
		} else {
			ui.Hint(os.Stdout, "no project picks %s given to you any more: vmchamp setup takes %s back, or run this:", count(len(removed), "device"), plural2(len(removed), "it", "them"))
		}
		fmt.Println(ui.Cyan(usb.RuleHelp(out)))
		return nil
	}
	titles := func(sps []usb.Spec) string {
		var ts []string
		for _, sp := range sps {
			t := sp.String()
			for _, d := range h.USB {
				if sp.Matches(d) {
					t = d.Title()
					break
				}
			}
			ts = append(ts, t)
		}
		return strings.Join(ts, " and ")
	}
	var qs []string
	if len(added) > 0 {
		qs = append(qs, fmt.Sprintf("make %s yours on this host while a project picks it, so %s can use it?", titles(added), cmp.Or(name, "the machine")))
		var models []string
		for _, sp := range added {
			if sp.Serial == "" {
				models = append(models, fmt.Sprintf("%04x:%04x", sp.Vendor, sp.Product))
			}
		}
		if len(models) > 0 {
			ui.Warn(os.Stdout, "no serial number: the rule matches every device of model %s", strings.Join(models, ", "))
		}
	}
	if len(removed) > 0 {
		qs = append(qs, fmt.Sprintf("take back %s, which no project picks any more?", titles(removed)))
	}
	how := "sudo writes " + usb.RuleFile
	if out == "" {
		how = "sudo removes " + usb.RuleFile
	}
	q := strings.Join(qs, " ") + ui.Aside(how)
	ok, err := ui.Confirm(ctx, stdin, os.Stdout, q, true)
	if err != nil {
		return err
	}
	if !ok {
		if len(added) > 0 {
			fmt.Println("nothing changed" + ui.Aside("the next vmchamp setup asks again"))
		}
		return nil
	}
	if err := writeSystemFile(ctx, usb.RuleFile, out); err != nil {
		return fmt.Errorf("the udev rule: %w", err)
	}
	if len(added) > 0 {
		fmt.Println("made " + titles(added) + " yours" + ui.Aside("a running machine gets "+plural2(len(added), "it", "them")+" in a moment"))
	}
	if len(removed) > 0 {
		fmt.Println("took back " + titles(removed))
	}
	return nil
}

// rmDevices is giveDevices after rm removed a project whose settings
// (old) picked devices: it prints the commands that take back what no
// saved project picks any more (setup's form asks to as well).
func rmDevices(ctx context.Context, old *settings.Settings) {
	if old == nil || old.Devices == "" {
		return
	}
	if err := giveDevices(ctx, &settings.Settings{}, settings.Host{}, false); err != nil {
		ui.Warn(os.Stdout, "the udev rule: %v", err)
	}
}

// hostUserName is the user's name on the host, as udev's OWNER takes it.
func hostUserName() string {
	if u, err := osuser.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}
