package main

import (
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
)

// installSystemFile writes content to path (one of ownSystemFiles) with
// sudo, "" removes it, and has the system take it up.
func installSystemFile(ctx context.Context, path, content string) error {
	if !slices.Contains(ownSystemFiles, path) {
		return fmt.Errorf("%s is not vmchamp's own: vmchamp writes no other system file", path)
	}
	return sudoWrite(ctx, path, content)
}

// giveDevices keeps usb.RuleFile in step with what the user's projects
// pick, after setup saved s (was cur, nil: new): a rule that gives the
// user each device s names they may not open; none for one s no longer
// names (cur did) that no other project names; no file once it holds
// nothing. Only one cur named: another VMCHAMP_DIR's projects are not
// seen here. Only from the form (ask) and after a question; KEY=VALUE
// only prints the commands.
func giveDevices(ctx context.Context, cur, s *settings.Settings, h settings.Host, ask bool) error {
	name := s.Name
	add := settings.DevicesToGive(s, h)
	var dropped []usb.Spec
	if cur != nil {
		dropped = cur.DeviceSpecs()
	}
	named := s.DeviceSpecs()
	for _, n := range savedNames() {
		if o, err := settings.Load(n.path); err == nil && o != nil {
			named = append(named, o.DeviceSpecs()...)
		}
	}
	user := hostUserName()
	b, err := readSystemFile(usb.RuleFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out, added, removed, changed := usb.UpdateRules(string(b), user, add, func(sp usb.Spec) bool {
		return slices.Contains(named, sp) || !slices.Contains(dropped, sp)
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
			ui.Warn(os.Stdout, "%d of the devices are not yours on this host: vmchamp setup (the form) gives them to you, or:", len(added))
		} else {
			fmt.Printf("No project picks %d device(s) given to you any more: vmchamp setup (the form) takes them back, or:\n", len(removed))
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
		qs = append(qs, fmt.Sprintf("Pass %s through to %s via udev?", titles(added), name))
	}
	if len(removed) > 0 {
		qs = append(qs, fmt.Sprintf("Drop the udev rule of %s (no project passes it through any more)?", titles(removed)))
	}
	how := "sudo writes " + usb.RuleFile
	if out == "" {
		how = "sudo removes " + usb.RuleFile
	}
	q := strings.Join(qs, " ") + " " + ui.Dim("("+how+")")
	ok, err := ui.Confirm(ctx, stdin, os.Stdout, q, true)
	if err != nil {
		return err
	}
	if !ok {
		if len(added) > 0 {
			fmt.Println("The machine gets them once they are yours; the next vmchamp setup asks again.")
		}
		return nil
	}
	if err := writeSystemFile(ctx, usb.RuleFile, out); err != nil {
		return fmt.Errorf("the udev rule: %w", err)
	}
	if len(added) > 0 {
		fmt.Println("Yours now: a running machine takes them in a moment (vmchamp status).")
	}
	return nil
}

// hostUserName is the user's name on the host, as udev's OWNER takes it.
func hostUserName() string {
	if u, err := osuser.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}
