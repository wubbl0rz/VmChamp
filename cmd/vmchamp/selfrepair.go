package main

// vmchamp self repair sets up vmchamp's own parts on this host anew, never a
// machine or a project.

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

func selfRepairFlags() (fl *flag.FlagSet, yes *bool) {
	fl = newFlags("self repair")
	yes = fl.Bool("yes", false, "do not ask")
	fl.BoolVar(yes, "y", false, "")
	return fl, yes
}

type repairPart struct {
	label  string
	detail string
	// remove, if set, names what do removes after asking.
	remove string
	// ask, if set, is the part's own question (yes by default, no with
	// askNo) instead of the one for all removals.
	ask   string
	askNo bool
	// do does it and says so ("": do said it itself).
	do func(ctx context.Context) (string, error)
}

// repairEnv is what repair looks at and changes; tests replace it.
type repairEnv struct {
	assets  func(ctx context.Context) (engine.VMAssetsRepair, error)
	include func() (runcfg.IncludeState, error)
	builder func() (ok bool, size int64)
	unbuild func(ctx context.Context) error // removes the builder vm
	// oldBuilder is the builder vm of an earlier vmchamp (a leftover),
	// unbuildOld removes it.
	oldBuilder func() (engine.OldQBuilder, bool)
	unbuildOld func(ctx context.Context) error
	// login is the login machine of vmchamp auth (ok: it or its files are
	// there; logins: the tools logged in there); unlogin removes it.
	login   func(ctx context.Context) (ok bool, detail string, logins []string)
	unlogin func(ctx context.Context) error
	orphans func(ctx context.Context) ([]orphanSet, error)
	// oldBases are this setup's older base images no machine uses, per
	// engine (engine.OldBases); nil in a test without them.
	oldBases func(ctx context.Context) ([]oldBaseSet, error)
	leftover func(ctx context.Context) []check.Leftover
	remove   func(ctx context.Context, path string) error
	// setups are the ssh entries and Include lines of other setups that
	// are gone; dropSetup removes one (runcfg.RemoveStaleSetup).
	setups    func() []runcfg.StaleSetup
	dropSetup func(runcfg.StaleSetup) error
	// usbRules are the USB access rules no project uses and the rule
	// file without them ("": none left); writeRules writes it with sudo.
	usbRules   func() (unused []usb.Spec, rest string, err error)
	writeRules func(ctx context.Context, content string) error
	usbDevices func() []usb.Device // for the devices' names
	// oldGuest are the unpacked guest binaries of earlier vmchamp builds
	// (engine.OldGuestBinaries; a Mac's), rmGuest removes them; nil in a
	// test without them.
	oldGuest func() (dirs []string, size int64, err error)
	rmGuest  func(dirs []string) error
	// usbHelper is the Mac's USB helper (helperRepair); nil elsewhere and
	// in a test without it.
	usbHelper func() (fix string, steps []helperStep)
	runSteps  func(ctx context.Context, steps []helperStep) error
}

// oldBaseSet are the older base images (and their layers) OldBases found
// on one engine.
type oldBaseSet struct {
	engine string // for the line: its endpoint
	imgs   []engine.OwnImage
	rm     func(engine.OwnImage) error
}

// orphanSet are the build containers OrphanBuilds found on one engine.
type orphanSet struct {
	engine string // for the line: its endpoint
	builds []engine.OrphanBuild
	rm     func(engine.OrphanBuild) error
}

func hostRepairEnv(home string) repairEnv {
	return repairEnv{
		assets: engine.RepairVMAssets,
		include: func() (runcfg.IncludeState, error) {
			// Another setup's Include comes with its subdir and mark, as
			// at start: an Include without its subdir is one whose setup
			// is gone (runcfg.StaleSetups).
			if s := sshSetup(home); s.Own {
				if err := mkSSHSetup(home); err != nil {
					return runcfg.IncludeMissing, err
				}
			}
			return runcfg.FixInclude(home, sshSetup(home).Include)
		},
		builder: func() (bool, int64) {
			if !engine.HasQBuilder() {
				return false, 0
			}
			return true, engine.QBuilderUsage()
		},
		unbuild: func(ctx context.Context) error {
			unlock, err := engine.Lock(ctx, io.Discard, engine.EngineQBuilder)
			if err != nil {
				return err
			}
			defer unlock()
			return engine.DeleteQBuilder(ctx)
		},
		oldBuilder: engine.FindOldQBuilder,
		unbuildOld: func(ctx context.Context) error {
			unlock, err := engine.Lock(ctx, io.Discard, engine.EngineQBuilder)
			if err != nil {
				return err
			}
			defer unlock()
			return engine.DeleteOldQBuilder(ctx)
		},
		login: loginRepairState,
		unlogin: func(ctx context.Context) error {
			unlock, err := claudeLock(ctx, claudeLockWait)
			if err != nil {
				return err
			}
			defer unlock()
			return rmOne(ctx, authProject(), home, true, true)
		},
		orphans:  hostOrphans,
		oldBases: hostOldBases,
		leftover: func(ctx context.Context) []check.Leftover {
			mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
			ms, msErr, _ := installedMachines(mctx)
			cancel()
			var ls []check.Leftover
			for _, l := range check.FindLeftovers(&check.Env{Ctx: ctx, Home: home, Machines: ms, MachinesErr: msErr}, false) {
				if slices.Contains(check.RepairKinds, l.Kind) && len(l.Paths) > 0 {
					ls = append(ls, l)
				}
			}
			return ls
		},
		remove: removeHome,
		setups: func() []runcfg.StaleSetup { return check.StaleSSHSetups(home) },
		dropSetup: func(s runcfg.StaleSetup) error {
			_, err := runcfg.RemoveStaleSetup(home, s, check.SetupGone)
			return err
		},
		usbRules: unusedRules,
		writeRules: func(ctx context.Context, content string) error {
			return writeSystemFile(ctx, usb.RuleFile, content)
		},
		usbDevices: pluggedUSB,
		oldGuest:   engine.OldGuestBinaries,
		rmGuest:    engine.RemoveGuestBinaries,
		usbHelper:  helperRepair,
		runSteps:   runSudoSteps,
	}
}

// hostOrphans finds leftover build containers on each engine vmchamp knows
// (the default and those in projects' settings), each engine once.
func hostOrphans(ctx context.Context) ([]orphanSet, error) {
	registerSavedEngines()
	var sets []orphanSet
	seen := map[string]bool{}
	for _, ep := range engine.KnownEndpoints() {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		cli, err := engine.NewClientAt(cctx, ep)
		if err != nil {
			cancel()
			continue // not there, not answering: nothing of it to remove now
		}
		id, err := engine.EngineID(cli)
		if err != nil || seen[id] {
			cancel()
			continue
		}
		seen[id] = true
		obs, err := engine.OrphanBuilds(cctx, cli)
		cancel()
		if err != nil || len(obs) == 0 {
			continue
		}
		sets = append(sets, orphanSet{engine: ep.Host, builds: obs, rm: func(o engine.OrphanBuild) error { return engine.RemoveOrphanBuild(cli, o) }})
	}
	return sets, nil
}

// hostOldBases finds this setup's older base images no machine uses on
// each engine vmchamp knows, each engine once: neither recorded (start
// and self rebuild use those) nor under one of its machines.
func hostOldBases(ctx context.Context) ([]oldBaseSet, error) {
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	ms, msErr, _ := installedMachines(mctx)
	cancel()
	if msErr != nil {
		return nil, msErr // not knowing the machines, nothing is unused
	}
	recorded, err := engine.Bases()
	if err != nil {
		return nil, err
	}
	var sets []oldBaseSet
	seen := map[string]bool{}
	for _, ep := range engine.KnownEndpoints() {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		cli, err := engine.NewClientAt(cctx, ep)
		if err != nil {
			cancel()
			continue // not there, not answering: nothing of it to remove now
		}
		id, err := engine.BaseEngine(cli)
		if err != nil || seen[id] {
			cancel()
			continue
		}
		seen[id] = true
		keep := map[string]bool{}
		for _, b := range recorded[id] {
			keep[b.ID] = true
		}
		for _, m := range ms {
			if bid := m.Labels[engine.BaseIDLabel]; bid != "" {
				keep[bid] = true
			}
		}
		imgs, err := engine.OldBases(cctx, cli, keep)
		cancel()
		if err != nil {
			return nil, err
		}
		if len(imgs) > 0 {
			sets = append(sets, oldBaseSet{engine: ep.Host, imgs: imgs, rm: func(img engine.OwnImage) error {
				return engine.RemoveOwnImage(context.WithoutCancel(ctx), cli, img)
			}})
		}
	}
	return sets, nil
}

// selfRepair is vmchamp self repair [--yes]. It never touches projects,
// nor machines but the login machine of vmchamp auth, after its own
// question (no by default: the logins go with it). At once: the vm tools are extracted anew and checked (only checked
// while a vm machine runs from them), and the ssh Include is fixed. After
// asking: the builder vm, build containers a killed build left, this
// setup's older base images no machine uses (hostOldBases), the
// unpacked guest binaries of earlier vmchamp builds (a Mac's), ssh
// entries of gone machines, the ssh entries and Include lines of other
// setups that are gone (check.RepairKinds) and USB access rules no
// project uses (with sudo) are removed.
func selfRepair(ctx context.Context, args []string) error {
	fl, yes := selfRepairFlags()
	parseFlags(fl, args)
	if fl.NArg() > 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	engine.SetLockOwner("self repair")
	return runRepair(ctx, hostRepairEnv(home), home, *yes, ui.Interactive(), stdin, os.Stdout)
}

func runRepair(ctx context.Context, env repairEnv, home string, yes, interactive bool, in *bufio.Reader, out io.Writer) error {
	var parts []repairPart
	var errs []string
	fail := func(label string, err error) {
		parts = append(parts, repairPart{label: label, detail: ui.Red("failed") + ui.Aside(err.Error())})
		errs = append(errs, label)
	}

	if r, err := env.assets(ctx); err != nil {
		fail("vm tools", err)
	} else {
		parts = append(parts, repairPart{label: "vm tools", detail: assetsText(r, home)})
	}
	if state, err := env.include(); err != nil {
		fail("ssh Include", err)
	} else {
		parts = append(parts, repairPart{label: "ssh Include", detail: includeText(state)})
	}
	if ok, size := env.builder(); ok {
		parts = append(parts, repairPart{
			label:  "builder vm",
			detail: engine.QBuilderName + " (" + ui.Bytes(size) + ")" + ui.Aside("the next vm build sets it up anew"),
			remove: "the builder vm (" + ui.Bytes(size) + ")",
			do: func(ctx context.Context) (string, error) {
				return "removed the builder vm", env.unbuild(ctx)
			},
		})
	} else {
		parts = append(parts, repairPart{label: "builder vm", detail: ui.Dim("none · the next vm build sets it up")})
	}
	if env.oldBuilder == nil {
		// A test without one.
	} else if o, ok := env.oldBuilder(); ok {
		d := o.Name + " (" + ui.Bytes(o.Size) + ")"
		if o.Running {
			d += ", running"
		}
		parts = append(parts, repairPart{
			label:  "old builder vm",
			detail: d + ui.Aside("of an earlier vmchamp"),
			remove: "the old builder vm " + o.Name + " (" + ui.Bytes(o.Size) + ")",
			// A question of its own: the builder vm of today may stay.
			ask: "remove the old builder vm " + o.Name + " (" + ui.Bytes(o.Size) + ")?",
			do: func(ctx context.Context) (string, error) {
				return "removed the old builder vm", env.unbuildOld(ctx)
			},
		})
	}
	if env.login == nil {
		// A test without one.
	} else if ok, detail, logins := env.login(ctx); ok {
		what := "the login machine " + authName
		q := "remove " + what + "?"
		if len(logins) > 0 {
			what += " and the logins in it"
			q = "remove " + what + " (" + strings.Join(logins, ", ") + ")?"
		}
		parts = append(parts, repairPart{
			label: "login machine", detail: detail, remove: what, ask: q, askNo: true,
			do: func(ctx context.Context) (string, error) { return "", env.unlogin(ctx) },
		})
	} else {
		parts = append(parts, repairPart{label: "login machine", detail: ui.Dim("none · vmchamp auth makes it at the first login")})
	}
	sets, err := env.orphans(ctx)
	switch {
	case err != nil:
		fail("build containers", err)
	case len(sets) == 0:
		parts = append(parts, repairPart{label: "build containers", detail: ui.Dim("none left by a killed build")})
	default:
		for _, s := range sets {
			var ids []string
			for _, o := range s.builds {
				ids = append(ids, shortID(o.ID))
			}
			n := len(s.builds)
			parts = append(parts, repairPart{
				label:  "build containers",
				detail: fmt.Sprintf("%d left by a killed build", n) + ui.Aside(s.engine+", "+strings.Join(ids, ", ")),
				remove: fmt.Sprintf("%d %s", n, plural(n, "build container")),
				do: func(ctx context.Context) (string, error) {
					for _, o := range s.builds {
						if err := s.rm(o); err != nil {
							return "", err
						}
					}
					return fmt.Sprintf("removed %d %s", n, plural(n, "build container")), nil
				},
			})
		}
	}
	if env.oldBases != nil {
		parts = append(parts, oldBaseParts(ctx, env, fail)...)
	}
	if env.oldGuest == nil {
		// A test without them.
	} else if dirs, size, err := env.oldGuest(); err != nil {
		fail("guest binaries", err)
	} else if n := len(dirs); n > 0 {
		// Only a vmchamp that carries a linux build has them (a Mac's): no
		// line on Linux.
		what := fmt.Sprintf("%d old %s (%s)", n, plural2(n, "guest binary", "guest binaries"), ui.Bytes(size))
		parts = append(parts, repairPart{
			label:  "guest binaries",
			detail: fmt.Sprintf("%d (%s) of earlier vmchamp builds", n, ui.Bytes(size)),
			remove: what,
			do: func(context.Context) (string, error) {
				return "removed " + what, env.rmGuest(dirs)
			},
		})
	}
	if ls := env.leftover(ctx); len(ls) == 0 {
		parts = append(parts, repairPart{label: "leftovers", detail: ui.Dim("no ssh entries of gone machines")})
	} else {
		for _, l := range ls {
			parts = append(parts, repairPart{
				label:  "leftovers",
				detail: ui.Clean(l.Label) + ui.Aside(ui.Clean(l.Detail)),
				remove: ui.Clean(l.Label),
				do: func(ctx context.Context) (string, error) {
					for _, p := range l.Paths {
						if err := env.remove(ctx, p); err != nil {
							return "", err
						}
					}
					return "removed " + ui.Clean(l.Label), nil
				},
			})
		}
	}
	for _, s := range env.setups() {
		what := "the ssh entries of the removed setup " + tildeHome(s.ConfigDir, home)
		if s.ConfigDir == "" {
			what = "the Include line for " + tildeHome(s.Dir, home)
		}
		parts = append(parts, repairPart{
			label:  "ssh setups",
			detail: check.StaleSetupText(home, s),
			remove: what,
			do: func(ctx context.Context) (string, error) {
				return "removed " + what, env.dropSetup(s)
			},
		})
	}
	switch un, rest, err := env.usbRules(); {
	case err != nil:
		fail("usb access", err)
	case len(un) > 0:
		n := len(un)
		titles := deviceTitles(un, env.usbDevices())
		what := "the access " + plural2(n, "rule", "rules") + " for " + titles
		parts = append(parts, repairPart{
			label:  "usb access",
			detail: count(n, "rule") + " no project uses" + ui.Aside(titles),
			remove: what,
			ask:    "no project uses " + count(n, "USB device") + " any more: let sudo remove " + plural2(n, "its rule", "their rules") + "?",
			do: func(ctx context.Context) (string, error) {
				return "removed " + what, env.writeRules(ctx, rest)
			},
		})
	}
	if env.usbHelper != nil {
		if fix, steps := env.usbHelper(); fix != "" {
			remove := fix == "remove"
			what := "the USB helper"
			p := repairPart{label: "usb helper", remove: what}
			if remove {
				p.detail = "no project has devices"
				p.ask = "no project has USB devices any more: let sudo remove the USB helper (" + usb.HelperBin + ", " + usb.HelperPlist + ")?"
				p.do = func(ctx context.Context) (string, error) { return "removed " + what, env.runSteps(ctx, steps) }
			} else {
				p.detail = "another vmchamp's"
				p.remove = "the old USB helper"
				p.ask = "the USB helper is another vmchamp's: let sudo put in this one?"
				p.do = func(ctx context.Context) (string, error) {
					return "put in this vmchamp's USB helper", env.runSteps(ctx, steps)
				}
			}
			parts = append(parts, p)
		}
	}

	var removals, own []repairPart
	var kv ui.KVList
	for _, p := range parts {
		kv.Add(p.label, "%s", p.detail)
		switch {
		case p.ask != "":
			own = append(own, p)
		case p.remove != "":
			removals = append(removals, p)
		}
	}
	kv.Write(out)
	if !yes && !interactive && len(removals)+len(own) > 0 {
		var what []string
		for _, p := range slices.Concat(removals, own) {
			what = append(what, p.remove)
		}
		err := wouldAsk("remove "+strings.Join(what, ", ")+"?", "--yes")
		if len(errs) > 0 {
			err = fmt.Errorf("not repaired: %s; %w", strings.Join(errs, ", "), err)
		}
		return err
	}
	run := func(p repairPart) {
		done, err := p.do(ctx)
		if err != nil {
			ui.Error(out, fmt.Errorf("%s: %w", p.label, err))
			errs = append(errs, p.label)
			return
		}
		if done != "" {
			fmt.Fprintln(out, done)
		}
	}
	if len(removals) > 0 {
		var what []string
		for _, p := range removals {
			what = append(what, p.remove)
		}
		ok := yes
		if !yes {
			var err error
			if ok, err = ui.Confirm(ctx, in, out, "remove "+strings.Join(what, ", ")+"?", false); err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(out, "nothing removed")
			}
		}
		if ok {
			for _, p := range removals {
				run(p)
			}
		}
	}
	// Parts with their own question (sudo, the logins: it says so), yes by
	// default unless askNo.
	for _, p := range own {
		ok := yes
		if !yes {
			var err error
			if ok, err = ui.Confirm(ctx, in, out, p.ask, !p.askNo); err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(out, "kept "+p.remove)
			}
		}
		if ok {
			run(p)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("not repaired: %s", strings.Join(errs, ", "))
	}
	return nil
}

// oldBaseParts are the lines of this setup's older base images, one per
// engine with some; their removal goes with the other removals.
func oldBaseParts(ctx context.Context, env repairEnv, fail func(string, error)) []repairPart {
	const label = "older bases"
	sets, err := env.oldBases(ctx)
	if err != nil {
		fail(label, err)
		return nil
	}
	if len(sets) == 0 {
		return []repairPart{{label: label, detail: ui.Dim("none no machine uses")}}
	}
	var parts []repairPart
	for _, s := range sets {
		n, size := 0, int64(0)
		for _, img := range s.imgs {
			size += img.Size
			if img.What != "features layer" {
				n++
			}
		}
		what := fmt.Sprintf("%d older %s (%s)", n, plural(n, "base image"), ui.Bytes(size))
		parts = append(parts, repairPart{
			label:  label,
			detail: fmt.Sprintf("%d (%s) no machine uses", n, ui.Bytes(size)) + ui.Aside(s.engine+", of earlier builds of this setup"),
			remove: what,
			do: func(ctx context.Context) (string, error) {
				for _, img := range s.imgs {
					if err := s.rm(img); err != nil {
						return "", err
					}
				}
				return "removed " + what, nil
			},
		})
	}
	return parts
}

// loginRepairState is the login machine for self repair: there when its
// machine or its files are; detail its state, logins the tools logged in.
func loginRepairState(ctx context.Context) (ok bool, detail string, logins []string) {
	p := authProject()
	m, err := authMachine(ctx, p)
	home, _ := p.HomeDir()
	_, herr := os.Stat(home)
	if m == nil && herr != nil && !hasSettings(p) {
		return false, "", nil
	}
	if _, err := claudeHostLogin(); err == nil {
		logins = append(logins, "claude")
	}
	if _, err := codexHostLogin(); err == nil {
		logins = append(logins, "codex")
	}
	state := "no machine"
	switch {
	case err != nil:
		state = err.Error()
	case m != nil:
		state = m.State
	}
	in := "no login"
	if len(logins) > 0 {
		in = "logged in: " + strings.Join(logins, ", ")
	}
	return true, authName + ui.Aside(state) + ui.Aside(in), logins
}

func assetsText(r engine.VMAssetsRepair, home string) string {
	if !r.Embedded {
		if runtime.GOOS == "darwin" {
			return ui.Dim("none built in")
		}
		return ui.Dim("none built in · vm machines use the host's qemu and virtiofsd")
	}
	was := ""
	switch r.Was {
	case "":
		was = "fine"
	case "missing":
		was = "missing"
	default:
		was = "damaged: " + r.Was
	}
	if r.InUse {
		if r.Was == "" {
			return "fine" + ui.Aside("in use, not extracted again")
		}
		return ui.Yellow(was) + ui.Aside("in use · vmchamp stop, then vmchamp self repair again")
	}
	return "extracted again into " + tildeHome(r.Dir, home) + " and checked" + ui.Aside("it was "+was)
}

func includeText(state runcfg.IncludeState) string {
	switch state {
	case runcfg.IncludeMissing:
		return "added at the top of ~/.ssh/config" + ui.Aside("it was missing")
	case runcfg.IncludeLate:
		return "moved to the top of ~/.ssh/config" + ui.Aside("it was "+state.String())
	}
	return "at the top of ~/.ssh/config"
}
