package check

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// engineTimeout bounds each call to the host's engine.
const engineTimeout = 4 * time.Second

// baseMaxAge is how old a base image gets before check suggests vmchamp
// build (the build's own baseMaxAge).
const baseMaxAge = 7 * 24 * time.Hour

// Engine is what builds the images (the host's engine or the builder
// VM) and vmchamp's images on the engine. The builder also makes vm
// disks, so its items show for a vm project (or none), for a container one
// only with Verbose. It never starts the builder.
func Engine(e *Env) Section {
	s := Section{Title: "engine"}
	vm := !engine.CapsOf(e.Backend).HostEngine
	qb := func(why string) []Item {
		qi, err := engine.QBuilderStatus()
		n, used := engine.VMBaseDisks()
		return qbuilderItems(qi, err, n, used, why)
	}
	b := builder{name: builderLabel, can: engine.DetectVMHost().OK(), items: qb}
	items, built := engineItems(e, b)
	s.Items = append(s.Items, items...)
	if !engine.BuildInVM() {
		s.Items = append(s.Items, stoppedItems(engineChoices(ctxOf(e)), downKind(items))...)
	}
	if !built && (vm || e.Verbose) {
		s.Items = append(s.Items, qb("")...)
	}
	if o, ok := engine.FindOldQBuilder(); ok {
		s.Items = append(s.Items, oldBuilderItem(o))
	}
	return s
}

// engineChoices is engine.EngineChoices; a var for tests (it asks the
// host's real sockets).
var engineChoices = engine.EngineChoices

// stoppedItems are the engines of choices that are installed but not
// running (setup shows them grey), but for one of kind down, which the
// container engine item reports already. As in setup: no start command.
func stoppedItems(choices []engine.Candidate, down string) []Item {
	var items []Item
	for _, c := range choices {
		if c.Missing != "not running" || c.Label == "" && c.Kind == down {
			continue
		}
		items = append(items, Item{Status: Info, Label: c.Name(), Detail: c.Missing, Brief: c.Missing})
	}
	return items
}

// downKind is the kind of the host engine if items report it as not
// usable, else "".
func downKind(items []Item) string {
	for _, it := range items {
		if it.Label == "container engine" && it.Status != OK {
			if ep, err := engine.HostEndpoint(); err == nil {
				return engine.KindOf(ep)
			}
		}
	}
	return ""
}

// oldBuilderItem is the builder vm of an earlier vmchamp: a leftover.
func oldBuilderItem(o engine.OldQBuilder) Item {
	d := o.Name + " (" + ui.Bytes(o.Size) + ")"
	if o.Running {
		d += " · running"
	}
	d += " · of an earlier vmchamp"
	return Item{Status: Warn, Label: "old builder vm", Detail: d, Brief: d,
		Hint: "vmchamp self repair · removes it; the next vm build sets up " + engine.QBuilderName}
}

// builder is the VM that builds where the host's engine does not: its
// name, whether it runs here, and its items given why it builds.
type builder struct {
	name  string
	can   bool
	items func(why string) []Item
}

// builds are b's items when it builds because of why; env: because of
// $VMCHAMP_ENGINE. Without VMs no machine can run.
func (b builder) builds(env bool, why string) []Item {
	if !b.can {
		hint := engine.NoMachinesHint
		if env {
			hint = "unset VMCHAMP_ENGINE to use the host's engine"
			if engine.VMsHint != "" {
				hint += ", or " + engine.VMsHint + " (see host)"
			}
		}
		return []Item{{Status: Fail, Label: "machines", Detail: "none can run here: " + why + " and no VMs (" + engine.NoVMs + ")",
			Hint: hint}}
	}
	return b.items(why)
}

// qbuilderItems are the builder VM of i (err: its cache dir) and the
// n vm base disks, taking used; why, if not "", is why builds go to it.
func qbuilderItems(i engine.QBuilderInfo, err error, n int, used int64, why string) []Item {
	if err != nil {
		return []Item{{Status: Warn, Label: builderLabel, Detail: oneLine(err.Error())}}
	}
	// The running builder may be another cache's (XDG_CACHE_HOME), so
	// RunningRev can differ from what this cache holds.
	img := Item{Status: Info, Label: builderLabel}
	switch {
	case i.Running && i.RunningRev != "" && i.RunningRev != i.Rev:
		if !i.Cached {
			img.Brief = "not made yet, "
		}
		img.Brief += "running " + i.RunningRev + ", outdated · " + i.Rev
	case i.Running:
		img.Brief = "running"
	case i.Cached:
		img.Brief = "stopped"
	default:
		img.Brief = "(none yet)"
	}
	if why != "" {
		img.Brief += " · builds: " + why
	}
	items := []Item{img}
	if i.Old > 0 {
		// Rare: the builder's start removes them, unless one runs.
		items = append(items, Item{Status: Info, Label: "old builder images", Detail: plural(i.Old, "image") + " (" + ui.Bytes(i.OldBytes) + ")",
			Hint: "the builder's next start removes them"})
	}
	data := Item{Status: Info, Label: "builder data disk", Brief: "no data disk yet"}
	if i.DataSize > 0 {
		data.Brief = "data " + ui.Bytes(i.DataUsed) + " of " + ui.Bytes(i.DataSize)
	}
	bases := Item{Status: Info, Label: "vm base disks", Brief: "no base disks"}
	if n > 0 {
		bases.Brief = plural(n, "base disk") + " (" + ui.Bytes(used) + ")"
	}
	return append(items, data, bases)
}

// engineItems are the host's engine, or b's items where b builds instead
// (built).
func engineItems(e *Env, b builder) (items []Item, built bool) {
	ep, err := engine.HostEndpoint()
	switch {
	case engine.BuildInVM():
		return b.builds(true, "VMCHAMP_ENGINE=vm"), true
	case errors.Is(err, engine.ErrNoEngine):
		return b.builds(false, "no container engine"), true
	case err != nil:
		return []Item{{Status: Fail, Label: "container engine", Detail: oneLine(err.Error()),
			Hint: "fix that docker context, or point DOCKER_HOST at an engine"}}, false
	}
	desc := ep.Host + " (" + ep.Source + ")"
	if strings.HasPrefix(ep.Host, "ssh://") {
		return []Item{{Status: Warn, Label: "container engine", Detail: desc + " is ssh, not supported",
			Hint: "point DOCKER_HOST at a unix:// or tcp:// endpoint" + inVM(", or set VMCHAMP_ENGINE=vm to build in a VM")}}, false
	}
	ctx, cancel := context.WithTimeout(ctxOf(e), engineTimeout)
	defer cancel()
	cli, err := engine.NewClient(ctx)
	if err != nil {
		return unusableItems(ep, err, e.Backend, b)
	}
	items = append(items, Item{Status: OK, Label: "container engine", Brief: engineBrief(engine.EngineVersion(ctx, cli), ep)})
	if e.Verbose && engine.OnMac() {
		items = append(items, otherEngineItems(otherEngines(ctx, ep), engine.SwitchCommand)...)
	}
	if r, elsewhere := engine.EngineRefusal(cli); e.Backend == "" || engine.CapsOf(e.Backend).HostEngine {
		// It may still build the vm backend's bases.
		switch {
		case r != "":
			it := Item{Status: Fail, Label: "container machines", Detail: r}
			if e.Backend == "" {
				it.Status = Warn
			}
			items = append(items, it)
		case elsewhere != "":
			// Brief too: self status --verbose shows only Briefs of the
			// items that are fine.
			items = append(items, Item{Status: Info, Label: "container machines", Brief: elsewhere, Detail: elsewhere})
		}
	}
	// Only the project's builds use the engine of a vm project: tun a warning.
	n, err := engine.NotesOf(ctx, cli)
	items = append(items, noteItems(n, err, e.Backend, !engine.CapsOf(e.Backend).HostEngine)...)

	imgs, err := cli.ListImages(docker.ListImagesOptions{Context: ctx})
	if err != nil {
		items = append(items, Item{Status: Warn, Label: "images", Detail: "cannot list them: " + oneLine(err.Error())})
	} else {
		items = append(items, imageItems(imgs, ownBases(cli, e.Machines), time.Now())...)
	}
	return items, false
}

// otherEngines is engine.OtherEngines; tests keep off the host's engines.
var otherEngines = engine.OtherEngines

// engineBrief is the engine's line: "docker 29.9.3 in Docker Desktop ·
// docker context desktop-linux", with where vmchamp took it from unless
// that is a default socket.
func engineBrief(version string, ep engine.Endpoint) string {
	brief := version // "podman 5.4.2"
	if brief == "" {
		brief = "engine"
	}
	if p := engine.Product(ep.Host); p != "" {
		brief += " in " + p
	}
	if ep.Named() || ep.Source == engine.SettingsSource {
		brief += " · " + ep.Source
	}
	return brief
}

// otherEngineItems are the other engines that answer (engine.OtherEngines),
// one line each with how to make it the engine of new machines.
func otherEngineItems(cs []engine.Candidate, switchCmd func(engine.Endpoint) string) []Item {
	var items []Item
	for _, c := range cs {
		label := cmp.Or(engine.Product(c.Host), c.Host)
		items = append(items, Item{Status: Info, Label: label,
			Brief: cmp.Or(c.Version, engine.KindOf(c.Endpoint), "an engine") + " answers too · " + switchCmd(c.Endpoint) + " for new machines"})
	}
	return items
}

// unusableItems are the engine when NewClient failed with err on ep,
// backend the project's (Env.Backend). A default socket that does not
// answer is no engine where b runs (a Warn: b builds, built), unless the
// project's machine is a container of it; an engine the user named stays
// a Fail.
func unusableItems(ep engine.Endpoint, err error, backend string, b builder) (items []Item, built bool) {
	desc := ep.Host + " (" + ep.Source + ")"
	reason := engine.DownReason(err)
	hint := DownHint(ep, err)
	if errors.Is(err, engine.ErrDefaultEngineDown) && b.can && !engine.CapsOf(backend).HostEngine {
		it := Item{Status: Warn, Label: "container engine",
			Detail: desc + " not usable (" + reason + "); builds use the " + b.name, Hint: hint}
		return append([]Item{it}, b.items("host engine not usable")...), true
	}
	return []Item{{Status: Fail, Label: "container engine", Detail: desc + " does not answer (" + reason + ")", Hint: hint}}, false
}

// DownHint is what to do about the engine at ep not answering with err
// (NewClient's error).
func DownHint(ep engine.Endpoint, err error) string {
	if engine.PermissionDenied(err) {
		return engine.PermissionHint(ep)
	}
	return startHint(ep)
}

// inVM is s, advice to build in a vm, "" on a system without vms.
func inVM(s string) string {
	if !engine.VMsHere {
		return ""
	}
	return s
}

// startHint is what to do about the engine at ep not answering.
func startHint(ep engine.Endpoint) string {
	switch {
	case ep.Source == engine.SettingsSource:
		return engine.StartHint(ep) + "; the machine stays on " + engine.Describe(ep) + " (vmchamp rm, then vmchamp setup, to make it on another engine)"
	case ep.Source == "default socket" && engine.KindOf(ep) == engine.KindPodman:
		return engine.StartHint(ep) + inVM(", or set VMCHAMP_ENGINE=vm to build in a VM")
	case ep.Source == "default socket" && engine.OnMac():
		return engine.StartHint(ep) + inVM(", or set VMCHAMP_ENGINE=vm to build in a VM")
	case ep.Source == "default socket":
		return startDocker + inVM(" · or set VMCHAMP_ENGINE=vm to build in a VM")
	case strings.HasPrefix(ep.Source, "$"):
		return "start it, or unset " + ep.Source[1:] + inVM(" (VMCHAMP_ENGINE=vm builds in a VM)")
	default:
		return "start it, or switch the docker context (docker context use default)"
	}
}

// imageCount is a number of images and their size.
type imageCount struct {
	n    int
	size int64
}

func (c imageCount) String() string { return fmt.Sprintf("%d (%s)", c.n, ui.Bytes(c.size)) }

// baseIDs are the base images of this setup on an engine, by ID: current,
// those its next start or vmchamp self rebuild uses (recorded, a ref one of
// its machines is of), and inUse, those its machines are on.
type baseIDs struct{ current, inUse, recorded map[string]bool }

// ownBases are the base images of this setup (its record, machines ms) on
// cli's engine.
func ownBases(cli *docker.Client, ms []engine.Machine) baseIDs {
	ids := baseIDs{current: map[string]bool{}, inUse: map[string]bool{}, recorded: map[string]bool{}}
	eid, err := engine.BaseEngine(cli)
	if err != nil {
		return ids
	}
	recorded, _ := engine.Bases()
	return basesOf(recorded[eid], ms)
}

// basesOf are the base images of a setup with the records refs of one
// engine and machines ms.
func basesOf(refs map[string]engine.Base, ms []engine.Machine) baseIDs {
	ids := baseIDs{current: map[string]bool{}, inUse: map[string]bool{}, recorded: map[string]bool{}}
	for _, b := range refs {
		ids.recorded[b.ID] = true
	}
	for _, m := range ms {
		if b, ok := refs[m.Labels[engine.BaseRefLabel]]; ok && b.ID != "" {
			ids.current[b.ID] = true
		}
		if id := m.Labels[engine.BaseIDLabel]; id != "" {
			ids.inUse[id] = true
		}
	}
	return ids
}

// imageItems sums up vmchamp's images, and the dangling ones, at now. Only
// the current bases of own count for their age: older ones (a machine
// still on one, other setups', earlier vmchamp builds') stay until removed,
// and self rebuild does not touch them. Sizes count shared layers once per
// image: an upper bound.
func imageItems(imgs []docker.APIImages, own baseIDs, now time.Time) []Item {
	var cur, older, dangling imageCount
	var oldest int64
	inUse, unused := 0, 0
	for _, img := range imgs {
		switch tags := realTags(img.RepoTags); {
		case len(tags) == 0:
			dangling.n++
			dangling.size += img.Size
		case !hasTagPrefix(tags, plan.BaseRepo+":"):
		case own.current[img.ID]:
			cur.n++
			cur.size += img.Size
			if oldest == 0 || img.Created < oldest {
				oldest = img.Created
			}
		default:
			older.n++
			older.size += img.Size
			if own.inUse[img.ID] {
				inUse++
			} else if engine.OwnSetup(img.Labels) && !own.recorded[img.ID] {
				unused++
			}
		}
	}
	var items []Item
	if cur.n > 0 {
		built := time.Unix(oldest, 0)
		b := Item{Status: Info, Label: "base images", Brief: plural(cur.n, "base image")}
		if now.Sub(built) > baseMaxAge {
			b.Status, b.Detail = Warn, cur.String()+" · oldest built "+ui.AgoAt(built, now)
			b.Hint = "vmchamp self rebuild · rebuilds them with fresh packages"
		}
		items = append(items, b)
	}
	if older.n > 0 {
		d := older.String()
		if inUse > 0 {
			d += fmt.Sprintf(" · %d with machines on them", inUse)
		}
		d += " · of earlier builds or other setups"
		it := Item{Status: Info, Label: "older base images", Brief: plural(older.n, "older base image"), Detail: d}
		switch {
		case unused > 0:
			it.Hint = fmt.Sprintf("vmchamp self repair · removes %d of this setup no machine uses", unused)
		case inUse > 0:
			it.Hint = "vmchamp start · offers a machine on an older base the current one"
		}
		items = append(items, it)
	}
	if dangling.n > 0 {
		items = append(items, Item{Status: Info, Label: "dangling images", Detail: dangling.String(),
			Hint: "docker image prune · frees " + ui.Bytes(dangling.size) + ", of all untagged images, not only those of vmchamp"})
	}
	return items
}

// realTags are tags without the "<none>:<none>" of untagged images, as
// vmchamp names them (engine.ShortTag: not Podman's localhost/...).
func realTags(tags []string) []string {
	var r []string
	for _, t := range tags {
		if t != "<none>:<none>" && t != "" {
			r = append(r, engine.ShortTag(t))
		}
	}
	return r
}

func hasTagPrefix(tags []string, prefix string) bool {
	for _, t := range tags {
		if strings.HasPrefix(t, prefix) {
			return true
		}
	}
	return false
}

// noteItems are the engine's notes on its host n (tun a warning only with
// tunWarn), or, when the engine did not say (err), one warning that these
// were not checked: never left out without a word.
func noteItems(n engine.EngineNotes, err error, backend string, tunWarn bool) []Item {
	if err != nil {
		why := "the engine did not answer in time"
		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			why = oneLine(err.Error())
		}
		return []Item{{Status: Warn, Label: "engine checks", Detail: "/dev/net/tun, SELinux, AppArmor, rootful not checked · " + why}}
	}
	var items []Item
	if n.Tun != "" {
		it := Item{Status: Fail, Label: "/dev/net/tun", Detail: n.Tun, Hint: n.TunHint}
		if tunWarn {
			it.Status = Warn
		}
		items = append(items, it)
	}
	if n.SELinux != "" {
		items = append(items, Item{Status: Warn, Label: "SELinux", Detail: n.SELinux, Hint: "vmchamp setup · pick the vm backend, which SELinux confines"})
	}
	return append(items, hostNoteItems(backend, n.AppArmor, n.Rootful)...)
}

// hostNoteItems are the engine's notes (engine.NotesOf) for a project
// of backend (none: "") whose machine is a container: that machines run
// without AppArmor (a hint, with --verbose), and that root in one is
// root on the host's /work and home (a warning). A vm project's machine
// is no container: nothing.
func hostNoteItems(backend, apparmor, rootful string) []Item {
	onEngine := engine.CapsOf(backend).HostEngine
	if backend != "" && !onEngine {
		return nil
	}
	var items []Item
	if apparmor != "" {
		it := Item{Status: Info, Label: "AppArmor", Detail: apparmor, Hint: "vmchamp setup · pick the vm backend, which AppArmor confines"}
		if engine.OnMac() { // the engine VM's AppArmor; vms there have none
			it.Hint = ""
		}
		items = append(items, it)
	}
	if rootful != "" && onEngine {
		items = append(items, Item{Status: Warn, Label: "rootful engine", Detail: rootful,
			Hint: "sudo no in vmchamp setup leaves no root in the machine; the vm backend or rootless Podman keep it off the host"})
	}
	return items
}
