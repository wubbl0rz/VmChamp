package main

// A running machine keeps the guest helper (plan.GuestBin, the vmchamp
// that runs `vmchamp internal guest …` in it) it was started with: a vm
// gets this vmchamp's binary at every start, a container when it is made.
// After an upgrade the host's vmchamp is another one than the helper of a
// machine that still runs, and may ask it for what it does not know (the
// tool codexauth, 2026-12-15), or the other way round after a downgrade.
//
// No version scheme of its own: what tells the two apart is there already.
// A vm's runtime dir names the guest binary it booted with, by its hash
// (engine.GuestBinID); a container has the revision it was made with
// (engine.ContainerRev, bumped with every change to the helper).
//
//   - The login machine is vmchamp's own: before a use it is stopped and
//     started again (loginCurrent), which gives it this vmchamp's helper.
//   - Another machine is never restarted here (someone works in it). A
//     helper call that the helper did not understand says so plainly
//     (otherHelperError) instead of "unknown tool"; its bridge says it
//     once and then leaves the machine alone (authWatchOld), and vmchamp
//     auth and status show it until the restart (authBehind).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// ownGuestBinID is engine.GuestBinID of a GOARCH, read once per arch: it
// hashes the binary.
var ownGuestBinID = func(arch string) (string, error) {
	guestBinIDs.Lock()
	defer guestBinIDs.Unlock()
	if f, ok := guestBinIDs.of[arch]; ok {
		return f()
	}
	f := sync.OnceValues(func() (string, error) { return engine.GuestBinID(arch) })
	guestBinIDs.of[arch] = f
	return f()
}

var guestBinIDs = struct {
	sync.Mutex
	of map[string]func() (string, error)
}{of: map[string]func() (string, error){}}

// otherHelper tells whether the running machine m has the guest helper of
// another vmchamp than this one: a vm that booted with another binary, a
// container of another revision. False when that is not known.
func otherHelper(m *engine.Machine) bool {
	if m == nil || !m.Running() {
		return false
	}
	c := m.Caps()
	if c.RevLabel != "" {
		return m.Labels[c.RevLabel] != c.Rev
	}
	if !c.HostGuestBin {
		return false
	}
	dir := machineGuestBin(m)
	if dir == "" {
		return false
	}
	id, err := ownGuestBinID(engine.MachineArchOf(m))
	return err == nil && filepath.Base(dir) != id
}

// machineGuestBin is the guest binary dir the vm m booted with, "" if
// unknown; tests replace it.
var machineGuestBin = func(m *engine.Machine) string { return engine.PathsOf(m, "").GuestBin }

// authWaitsRestart are the tools of the setting auth (claude, codex) whose
// login the running machine m of p gets only after a restart (authBehind).
func authWaitsRestart(p *project.Project, s *settings.Settings, m *engine.Machine) (tools []string) {
	if s == nil || !otherHelper(m) {
		return nil
	}
	if l, err := claudeShared(); s.AuthClaude() && err == nil && claudeNotes.authBehind(p.VM(), true, l.Stamp()) {
		tools = append(tools, "claude")
	}
	if l, err := codexShared(); s.AuthCodex() && err == nil && codexNotes.authBehind(p.VM(), true, l.Stamp()) {
		tools = append(tools, "codex")
	}
	return tools
}

// helperBaffled tells from what a guest helper call printed on stderr
// that the helper did not understand it: a tool, a command of a tool or
// arguments it does not know. The texts are those of every vmchamp so far
// (commandError in runGuest, the tools' own "unknown").
func helperBaffled(stderr string) bool {
	for _, s := range []string{"unknown tool ", ": unknown \"", "usage: vmchamp internal guest", " arguments\n  vmchamp internal guest --help", "flag provided but not defined"} {
		if strings.Contains(stderr, s) {
			return true
		}
	}
	return false
}

// otherHelperError: the machine of p was started by another vmchamp, and
// its guest helper did not understand what this one asked of it.
type otherHelperError struct{ p *project.Project }

func (e *otherHelperError) Error() string {
	return fmt.Sprintf("%s was started by another vmchamp version, whose tools in the machine do not know this; restart it once: %s",
		e.p.Name, ui.Cyan(restartCmd(hereOpt(e.p))))
}

func isOtherHelper(err error) bool {
	_, ok := errors.AsType[*otherHelperError](err)
	return ok
}

// helperOther is otherHelper for p's machine as it is now; tests replace it.
var helperOther = func(ctx context.Context, p *project.Project) bool {
	m, err := findVM(ctx, p, savedBackend(p), io.Discard)
	return err == nil && otherHelper(m)
}

// helperError is err, the failure of a guest helper call in p's machine
// that printed stderr, or an otherHelperError in its place when the
// helper is another vmchamp's and did not understand the call.
func helperError(ctx context.Context, p *project.Project, err error, stderr string) error {
	if err == nil || !helperBaffled(stderr) || !helperOther(context.WithoutCancel(ctx), p) {
		return err
	}
	return &otherHelperError{p}
}

// loginStale says why the running login machine m is restarted before a
// use: its guest helper is another vmchamp's, or it has an older machine
// revision (the start replaces it then; its home with the logins stays).
// "" when it is current.
func loginStale(m *engine.Machine) string {
	if otherHelper(m) {
		return "it was started by another vmchamp version"
	}
	if r, err := strconv.Atoi(m.Labels[machineRevLabel]); m.Running() && err == nil && r < plan.MachineRev {
		return "it has updates"
	}
	return ""
}

// loginCurrent is the running login machine m, restarted first when it is
// stale (loginStale): stopped and started as vmchamp starts it
// (loginMachineBoot). Its caller holds the lock of the login machine
// (claudeLock), so no renewal and no other command uses it meanwhile.
func loginCurrent(ctx context.Context, p *project.Project, m *engine.Machine) (*engine.Machine, error) {
	why := loginStale(m)
	if why == "" {
		return m, nil
	}
	fmt.Fprintf(os.Stderr, "%s: restarting the login machine: %s\n", authName, why)
	if err := claudeLoginStop(ctx); err != nil {
		return nil, fmt.Errorf("stopping the login machine for its restart: %w", err)
	}
	if err := loginMachineBoot(ctx); err != nil {
		return nil, err
	}
	m, err := authMachine(ctx, p)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, fmt.Errorf("the login machine %s is not there after its start", authName)
	}
	return m, nil
}

// triesAgain is what follows a hand-over that failed with err, after sep:
// the bridge of the machine tries again, but not with a helper of another
// vmchamp (the error names the restart).
func triesAgain(err error, sep string) string {
	if isOtherHelper(err) {
		return ""
	}
	return sep + "its bridge tries again"
}

// authAddOld tells whether p's running machine gets the login of tool
// (claude, codex), just turned on, only after a restart: its helper is
// asked what it holds and does not know the tool. Tests replace it.
var authAddOld = func(ctx context.Context, p *project.Project, tool string) bool {
	var err error
	switch tool {
	case "claude":
		if run, running, rerr := claudeMachineRun(ctx, p); rerr == nil && running {
			_, err = claudeLook(ctx, run)
		}
	case "codex":
		if run, running, rerr := codexMachineRun(ctx, p); rerr == nil && running {
			_, err = codexLook(ctx, run)
		}
	}
	return isOtherHelper(err)
}

// authWatchOld is what a bridge does in a round once the helper of its
// machine turned out to be another vmchamp's (otherHelperError, said once
// by sayOnce): nothing in the machine, until the restart ends this bridge.
type authWatchOld bool

// note sets o for an otherHelperError.
func (o *authWatchOld) note(err error) {
	if isOtherHelper(err) {
		*o = true
	}
}

// authBehind tells whether the running machine vm waits for a restart to
// get the login of n: its helper is another vmchamp's (other) and it has
// not what the login machine has now (cur; zero: no login to hand on).
func (n loginNotes) authBehind(vm string, other bool, cur claudeauth.Stamp) bool {
	if !other || cur.ID == "" {
		return false
	}
	m, ok := n.markLoad(vm)
	return !ok || !m.Own && m.ID != cur.ID
}
