package check

import (
	"context"
	"errors"
	"fmt"
	"slices"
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

// Engine is what builds the images, the host's engine or the QEMU
// builder VM, and, on the host's engine, vmchamp's images and caches. The
// QEMU builder also makes the vm backend's disks: its items and the base
// disks come for a vm project (or none), for a container's only with
// Verbose. It never starts the builder.
func Engine(e *Env) Section {
	s := Section{Title: "engine"}
	vm := e.Backend != engine.BackendDocker
	qb := func(why string) []Item {
		qi, err := engine.QBuilderStatus()
		n, used := engine.VMBaseDisks()
		return qbuilderItems(qi, err, n, used, why)
	}
	b := builder{name: "qemu builder", can: engine.DetectVMHost().OK(), items: qb}
	items, built := engineItems(e, b)
	s.Items = append(s.Items, items...)
	if !built && (vm || e.Verbose) {
		s.Items = append(s.Items, qb("")...)
	}
	return s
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
			hint = "unset VMCHAMP_ENGINE to use the host's engine, or make /dev/kvm usable (see host)"
		}
		return []Item{{Status: Fail, Label: "machines", Detail: "none can run here: " + why + " and no VMs (no usable /dev/kvm)",
			Hint: hint}}
	}
	return b.items(why)
}

// qbuilderItems are the QEMU builder of i (err: its cache dir) and the
// n vm base disks, taking used; why, if not "", is why builds go to it.
func qbuilderItems(i engine.QBuilderInfo, err error, n int, used int64, why string) []Item {
	if err != nil {
		return []Item{{Status: Warn, Label: "qemu builder", Detail: oneLine(err.Error())}}
	}
	// The running builder may be another cache's (another
	// XDG_CACHE_HOME): one running of Rev is made, whatever this cache
	// holds.
	img := Item{Status: Info, Label: "qemu builder"}
	switch {
	case i.Running && i.RunningRev != "" && i.RunningRev != i.Rev:
		if !i.Cached {
			img.Brief = "not made yet, "
		}
		img.Brief += "running " + i.RunningRev + ", outdated"
	case i.Running:
		img.Brief = "running"
	case i.Cached:
		img.Brief = "stopped"
	default:
		img.Brief = "not made yet"
	}
	img.Brief += " · " + i.Rev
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
			Hint: "point DOCKER_HOST at a unix:// or tcp:// endpoint, or set VMCHAMP_ENGINE=vm to build in a VM"}}, false
	}
	ctx, cancel := context.WithTimeout(ctxOf(e), engineTimeout)
	defer cancel()
	cli, err := engine.NewClient(ctx)
	if err != nil {
		return unusableItems(ep, err, e.Backend, b)
	}
	brief := engine.EngineVersion(ctx, cli) // "podman 5.4.2"
	if brief == "" {
		brief = "engine"
	}
	items = append(items, Item{Status: OK, Label: "container engine", Brief: brief})
	if r, elsewhere := engine.EngineRefusal(cli); e.Backend != engine.BackendVM {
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
	if d, h := engine.TunProblem(cli); d != "" {
		it := Item{Status: Fail, Label: "/dev/net/tun", Detail: d, Hint: h}
		if e.Backend != engine.BackendDocker {
			// Only the project's builds use the engine.
			it.Status = Warn
		}
		items = append(items, it)
	}
	if d := engine.SELinuxNote(cli); d != "" {
		items = append(items, Item{Status: Warn, Label: "SELinux", Detail: d, Hint: "for a machine SELinux confines, use the vm backend"})
	}
	apparmor, rootful := engine.HostNotes(cli)
	items = append(items, hostNoteItems(e.Backend, apparmor, rootful)...)

	imgs, err := cli.ListImages(docker.ListImagesOptions{Context: ctx})
	if err != nil {
		items = append(items, Item{Status: Warn, Label: "images", Detail: "cannot list them: " + oneLine(err.Error())})
	} else {
		items = append(items, imageItems(imgs, time.Now())...)
	}
	// Only what an older vmchamp left: builds keep no caches any more.
	if vols, err := cli.ListVolumes(docker.ListVolumesOptions{Context: ctx}); err == nil {
		if it, ok := oldCachesItem(vols); ok {
			items = append(items, it)
		}
	}
	return items, false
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
	if errors.Is(err, engine.ErrDefaultEngineDown) && b.can && backend != engine.BackendDocker {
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

// startHint is what to do about the engine at ep not answering.
func startHint(ep engine.Endpoint) string {
	switch {
	case ep.Source == engine.SettingsSource:
		return engine.StartHint(ep) + "; the machine stays on " + engine.Describe(ep) + " (vmchamp rm, then vmchamp setup, to make it on another engine)"
	case ep.Source == "default socket" && engine.KindOf(ep) == engine.KindPodman:
		return engine.StartHint(ep) + ", or set VMCHAMP_ENGINE=vm to build in a VM"
	case ep.Source == "default socket":
		return "sudo systemctl start docker · or set VMCHAMP_ENGINE=vm to build in a VM"
	case strings.HasPrefix(ep.Source, "$"):
		return "start it, or unset " + ep.Source[1:] + " (VMCHAMP_ENGINE=vm builds in a VM)"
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

// imageItems sums up vmchamp's images, and the dangling ones, at now.
// Sizes count shared layers once per image: an upper bound.
func imageItems(imgs []docker.APIImages, now time.Time) []Item {
	var proj, base, dangling imageCount
	var oldest int64
	for _, img := range imgs {
		switch tags := realTags(img.RepoTags); {
		case len(tags) == 0:
			dangling.n++
			dangling.size += img.Size
		case hasTagPrefix(tags, plan.BaseRepo+":"):
			base.n++
			base.size += img.Size
			if oldest == 0 || img.Created < oldest {
				oldest = img.Created
			}
		case img.Labels[plan.LegacyImageLabel] != "" || hasTagPrefix(tags, plan.LegacyStateRepo+":"):
			// What self repair removes (engine.RemoveTags of these).
			proj.n++
			proj.size += img.Size
		}
	}
	var items []Item
	if proj.n > 0 {
		// vmchamp builds none any more: machines are made of the base.
		items = append(items, Item{Status: Warn, Label: "old project images", Detail: proj.String() + " · an older vmchamp built one per project",
			Hint: "vmchamp self repair · removes them, after asking"})
	}
	if base.n > 0 {
		built := time.Unix(oldest, 0)
		b := Item{Status: Info, Label: "base images", Brief: plural(base.n, "base image")}
		if now.Sub(built) > baseMaxAge {
			b.Status, b.Detail = Warn, base.String()+" · oldest built "+ui.AgoAt(built, now)
			b.Hint = "vmchamp self rebuild · the bases anew with fresh packages"
		}
		items = append(items, b)
	}
	if dangling.n > 0 {
		items = append(items, Item{Status: Info, Label: "dangling images", Detail: dangling.String(),
			Hint: "docker image prune · frees " + ui.Bytes(dangling.size) + ", of all untagged images, not only vmchamp's"})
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

// oldCachesItem tells which of plan.OldCaches, the package caches of an
// older vmchamp, are in vols; ok is false if none is.
func oldCachesItem(vols []docker.Volume) (it Item, ok bool) {
	var left []string
	for _, v := range vols {
		if slices.Contains(plan.OldCaches, v.Name) {
			left = append(left, v.Name)
		}
	}
	if len(left) == 0 {
		return Item{}, false
	}
	return Item{Status: Warn, Label: "old package caches", Detail: strings.Join(left, ", ") + " · no longer used",
		Hint: "vmchamp self repair · removes them, after asking"}, true
}

// hostNoteItems are the engine's notes (engine.HostNotes) for a project
// of backend (none: "") whose machine is a container: that machines run
// without AppArmor (a hint, with --verbose), and that root in one is
// root on the host's /work and home (a warning). A vm project's machine
// is no container: nothing.
func hostNoteItems(backend, apparmor, rootful string) []Item {
	if backend == engine.BackendVM {
		return nil
	}
	var items []Item
	if apparmor != "" {
		items = append(items, Item{Status: Info, Label: "AppArmor", Detail: apparmor, Hint: "for a machine AppArmor confines, use the vm backend"})
	}
	if rootful != "" && backend == engine.BackendDocker {
		items = append(items, Item{Status: Warn, Label: "rootful engine", Detail: rootful,
			Hint: "sudo no in vmchamp setup leaves no root in the machine; the vm backend or rootless Podman keep it off the host"})
	}
	return items
}
