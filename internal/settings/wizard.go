package settings

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// custom is the answer to the size question that asks CPUs and memory.
const custom = "custom"

// Proposal is what Ask returns when every answer is Enter: cur, with a
// Linux this host can run, the git identity fresh from h (if cur has
// one) and the sizes within h's (Fit).
func Proposal(cur Settings, h Host) Settings {
	s := cur
	s.Distro = defaultDistro(cur).Name
	s.GitName, s.GitEmail = "", ""
	if h.GitName != "" && h.GitEmail != "" && cur.GitName != "" {
		s.GitName, s.GitEmail = h.GitName, h.GitEmail
	}
	if !slices.Contains(h.Backends(), s.Backend) {
		// Saved for a backend that does not run here.
		s.Backend = DefaultBackend(h)
	}
	s.fixNetwork(h.Vsock)
	if s.CPUs == 0 || s.MemMiB == 0 {
		// Saved for a container, which has no size: the default one, should
		// the backend become vm.
		d := Defaults(h)
		s.CPUs, s.MemMiB = d.CPUs, d.MemMiB
	}
	if s.DiskGiB == 0 {
		s.DiskGiB = DefaultDiskGiB // nor a disk
	}
	if !h.Git {
		s.Clone = false // locked: off
	}
	s.Fit(h) // saved on a bigger host, or by hand: within this one's
	s.TakeHost(h)
	return s
}

// Ask is the setup dialog: it asks on w, reads the answers from r and
// returns the new settings. Each question proposes Proposal's answer.
// Ctrl+C (ctx done) ends it with ctx's error.
func Ask(ctx context.Context, r *bufio.Reader, w io.Writer, cur Settings, h Host) (Settings, error) {
	s := Proposal(cur, h)
	switch {
	case h.NoMachines():
		ui.Warn(w, "%s", engine.ErrNoMachines)
	case len(h.Backends()) == 1:
		ui.Sub(w, "backend %s: this host cannot run VMs%s", s.Backend, noVMsWhy(h))
	}
	if len(h.Backends()) > 1 {
		var err error
		if s.Backend, err = askBackend(ctx, r, w, h, s.Backend); err != nil {
			return s, err
		}
		s.fixNetwork(h.Vsock)
	}
	d, err := askDistro(ctx, r, w, s)
	if err != nil {
		return s, err
	}
	s.Distro = d.Name
	if !s.Container() {
		// A container has no size: it takes what the host has.
		p, err := askSize(ctx, r, w, s, h)
		if err != nil {
			return s, err
		}
		if p != nil {
			s.CPUs, s.MemMiB = p.CPUs, p.MemMiB
		} else if s, err = askCustom(ctx, r, w, s, h); err != nil {
			return s, err
		}
		if s.DiskGiB, err = askDisk(ctx, r, w, s.DiskGiB); err != nil {
			return s, err
		}
	}
	return askRest(ctx, r, w, s, h)
}

// askBackend asks what runs the machine, proposing def, until it gets one
// of h.Backends.
func askBackend(ctx context.Context, r *bufio.Reader, w io.Writer, h Host, def string) (string, error) {
	for {
		a, err := ui.Field(ctx, r, w, "backend", def, backendHelp)
		if err != nil {
			return "", err
		}
		if b, err := parseBackend(h, a); err != nil {
			ui.Invalid(w, err.Error(), backendHelp)
		} else {
			return b, nil
		}
	}
}

// askNetwork asks what the machine reaches, proposing def, until it
// gets one of engine.Networks(backend, vsock).
func askNetwork(ctx context.Context, r *bufio.Reader, w io.Writer, backend string, vsock bool, def string) (string, error) {
	help := networkHelp
	if backend == engine.BackendVM && !vsock {
		// The form shows it as the row's note; the line mode has none.
		help += " · on vm, closed needs vhost-device-vsock (vmchamp self status)"
	}
	for {
		a, err := ui.Field(ctx, r, w, "network", def, help)
		if err != nil {
			return "", err
		}
		if n, err := parseNetwork(backend, vsock, a); err != nil {
			ui.Invalid(w, err.Error(), help)
		} else {
			return n, nil
		}
	}
}

// parseNetwork reads the name of one of engine.Networks(backend, vsock).
func parseNetwork(backend string, vsock bool, a string) (string, error) {
	a = strings.ToLower(strings.TrimSpace(a))
	ns := engine.Networks(backend, vsock)
	switch {
	case slices.Contains(ns, a):
		return a, nil
	case backend == engine.BackendVM && engine.IsolatedNetwork(a):
		return "", fmt.Errorf("%s needs vhost-device-vsock: %s", a, strings.Join(ns, ", "))
	}
	return "", fmt.Errorf("%q is not a network: %s", a, strings.Join(ns, ", "))
}

// fixNetwork makes s's Network one its Backend offers (with vsock or
// not): none, or closed for a vm without vsock, becomes the
// backend's default.
func (s *Settings) fixNetwork(vsock bool) {
	if !slices.Contains(engine.Networks(s.Backend, vsock), s.Network) {
		s.Network = engine.DefaultNetwork(s.Backend)
	}
}

// parseBackend reads the name of one of h.Backends.
func parseBackend(h Host, a string) (string, error) {
	a = strings.ToLower(strings.TrimSpace(a))
	bs := h.Backends()
	switch {
	case slices.Contains(bs, a):
		return a, nil
	case slices.Contains(engine.Backends, a):
		return "", fmt.Errorf("%s is not available on this host: %s", a, strings.Join(bs, " or "))
	}
	return "", fmt.Errorf("%q is not a backend: %s", a, strings.Join(bs, " or "))
}

// minDiskGiB: the disk holds the image (a dev image is a few GiB) and
// all that is installed on top; less would soon be full.
const minDiskGiB = 10

// askDisk asks the disk size in GiB ("20 GiB", "20g", "20gb" or "20"),
// proposing def.
func askDisk(ctx context.Context, r *bufio.Reader, w io.Writer, def int) (int, error) {
	for {
		a, err := ui.Field(ctx, r, w, "disk", strconv.Itoa(def)+" GiB", diskHelp)
		if err != nil {
			return def, err
		}
		n, err := parseDisk(a)
		if err == nil {
			return n, nil
		}
		ui.Invalid(w, err.Error(), diskHelp)
	}
}

// supportedDistros are the plan.Distros this host can run, moreDistros
// the plan.MoreDistros.
func supportedDistros() []*plan.Distro { return supported(plan.Distros) }
func moreDistros() []*plan.Distro      { return supported(plan.MoreDistros) }

func supported(all []*plan.Distro) []*plan.Distro {
	var ds []*plan.Distro
	for _, d := range all {
		if d.Supported() {
			ds = append(ds, d)
		}
	}
	return ds
}

// distroNamed is the Linux this host can run named a, of either list.
func distroNamed(a string) (*plan.Distro, error) {
	if d := plan.DistroByName(a); d != nil && d.Supported() {
		return d, nil
	}
	return nil, fmt.Errorf("%q is not one of the Linuxes", a)
}

// moreNames are moreDistros' names, for the help: "alma8, alma9, …".
func moreNames() string {
	var names []string
	for _, d := range moreDistros() {
		names = append(names, d.Name)
	}
	return strings.Join(names, ", ")
}

// defaultDistro is cur's Linux if this host can run it, else the first.
func defaultDistro(cur Settings) *plan.Distro {
	if d := cur.Linux(); d.Supported() {
		return d
	}
	return supportedDistros()[0]
}

// askDistro offers the plan.Distros this host can run by number or name,
// the plan.MoreDistros by name, proposing s's.
func askDistro(ctx context.Context, r *bufio.Reader, w io.Writer, s Settings) (*plan.Distro, error) {
	ds := supportedDistros()
	for i, d := range ds {
		fmt.Fprintf(w, "               %d) %-8s %s\n", i+1, d.Name, d.Title)
	}
	help := fmt.Sprintf("a number from 1 to %d, or the name", len(ds))
	if more := moreNames(); more != "" {
		fmt.Fprintf(w, "               %s\n", ui.Dim("more: "+more))
		help += ", also of one more"
	}
	for {
		a, err := ui.Field(ctx, r, w, "linux", s.Distro, help)
		if err != nil {
			return nil, err
		}
		if i, err := strconv.Atoi(a); err == nil && i >= 1 && i <= len(ds) {
			return ds[i-1], nil
		}
		d, err := distroNamed(a)
		if err == nil {
			return d, nil
		}
		ui.Invalid(w, err.Error(), help)
	}
}

// askSize offers the Presets, by number or name, proposing the one s
// has. It returns nil for custom, which s is when it has none.
func askSize(ctx context.Context, r *bufio.Reader, w io.Writer, s Settings, h Host) (*Preset, error) {
	ps := Presets(h)
	def := custom
	for i, p := range ps {
		if p.CPUs == s.CPUs && p.MemMiB == s.MemMiB {
			def = ps[i].Name
		}
	}
	for i, p := range ps {
		fmt.Fprintf(w, "               %d) %-8s %d CPUs, %s\n", i+1, p.Name, p.CPUs, FormatMem(p.MemMiB))
	}
	fmt.Fprintf(w, "               %d) %-8s %s\n", len(ps)+1, custom, ui.Dim(fmt.Sprintf("host: %d CPUs, %s", h.CPUs, hostMem(h))))
	help := fmt.Sprintf("a number from 1 to %d, or the name", len(ps)+1)
	for {
		a, err := ui.Field(ctx, r, w, "size", def, help)
		if err != nil {
			return nil, err
		}
		if a == custom || a == strconv.Itoa(len(ps)+1) {
			return nil, nil
		}
		for i, p := range ps {
			if a == p.Name || a == strconv.Itoa(i+1) {
				return &ps[i], nil
			}
		}
		ui.Invalid(w, fmt.Sprintf("%q is not a size", a), help)
	}
}

// askCustom asks CPUs and memory, proposing s's.
func askCustom(ctx context.Context, r *bufio.Reader, w io.Writer, s Settings, h Host) (Settings, error) {
	ask := func(label string, p *int, show func(int) string, parse func(string) (int, error), help string) error {
		for {
			a, err := ui.Field(ctx, r, w, label, show(*p), help)
			if err != nil {
				return err
			}
			if err = setInt(p, parse)(a); err == nil {
				return nil
			}
			ui.Invalid(w, err.Error(), help)
		}
	}
	if err := ask("cpus", &s.CPUs, strconv.Itoa, cpusParser(h), cpusHelp(h)); err != nil {
		return s, err
	}
	return s, ask("memory", &s.MemMiB, FormatMem, memParser(h), memHelp(h))
}

func hostMem(h Host) string {
	if h.MemMiB > 0 {
		return ui.Bytes(int64(h.MemMiB) << 20)
	}
	return "?"
}

// askRest asks the yes/no questions, proposing s's answers.
func askRest(ctx context.Context, r *bufio.Reader, w io.Writer, s Settings, h Host) (Settings, error) {
	var err error
	yes := func(label string, def bool, help string) bool {
		if err != nil {
			return def
		}
		var ok bool
		ok, err = ui.FieldYes(ctx, r, w, label, def, help)
		return ok
	}
	if h.GitName != "" && h.GitEmail != "" {
		if !yes("git", s.GitName != "", fmt.Sprintf("take over the git identity %s <%s>", h.GitName, h.GitEmail)) {
			s.GitName, s.GitEmail = "", ""
		} else {
			s.GitName, s.GitEmail = h.GitName, h.GitEmail
		}
	}
	s.SSHAgent = yes("ssh_agent", s.SSHAgent, agentHelp)
	if !s.Container() {
		s.Nested = yes("nested", s.Nested, nestedHelp)
	}
	if err == nil {
		s.Network, err = askNetwork(ctx, r, w, s.Backend, h.Vsock, s.Network)
	}
	// As in the form: locked, as off, without a git repo.
	if h.Git {
		s.Clone = yes("clone", s.Clone, cloneHelp)
	} else if err == nil {
		ui.KV(w, "clone", "%s  %s", ui.Dim("no"), ui.Dim(noGitNote))
	}
	if err == nil {
		s.NoSudo = !yes("sudo", !s.NoSudo, SudoHelp(s.Backend))
		if s.NoSudo {
			s.dropGroupFeatures(h)
		}
	}
	if err == nil && len(h.Features) > 0 {
		s.dropMisfitFeatures(h)
		s.Features, err = askFeatures(ctx, r, w, h, s)
	}
	s.NoClipboard = !yes("clipboard", !s.NoClipboard, clipboardHelp)
	return s, err
}

// askFeatures asks for the features, listing them, until it gets names
// of h.Features ("none" for none), proposing s's; with s's sudo no none
// that puts the user in a group (NoSudoConflict), none that does not
// fit s's backend and Linux or lacks what it needs: other features,
// nested (FeatureMisfit). Nothing is switched on for one.
func askFeatures(ctx context.Context, r *bufio.Reader, w io.Writer, h Host, s Settings) (string, error) {
	var help strings.Builder
	help.WriteString(featuresHelp + ":")
	// What each needs of the other features (all are typed at once).
	alone := s.Machine()
	alone.Features = nil
	for _, c := range h.Features {
		yours := ""
		if c.User {
			yours = " (yours)"
		}
		if why := c.Requires.Possible(s.Backend, s.Linux().Name, h.RequiresOf); why != "" {
			yours += " (not here: " + why + ")"
		} else if why := c.Requires.Missing(alone, h.RequiresOf); why != "" {
			yours += " (" + why + ")"
		}
		fmt.Fprintf(&help, "\n%s: %s%s", c.Name, c.Summary, yours)
	}
	d := strings.ReplaceAll(cmp.Or(s.Features, "none"), ",", " ")
	for {
		a, err := ui.Field(ctx, r, w, "features", d, help.String())
		if err != nil {
			return "", err
		}
		fs, err := ParseFeatures(a)
		for _, n := range fs {
			if err == nil && !slices.ContainsFunc(h.Features, func(c FeatureChoice) bool { return c.Name == n }) {
				err = fmt.Errorf("no feature %s (? lists them)", n)
			}
		}
		try := &Settings{NoSudo: s.NoSudo, Backend: s.Backend, Distro: s.Distro, Nested: s.Nested, Features: strings.Join(fs, ",")}
		if err == nil {
			err = try.NoSudoConflict(h.GroupsOf)
		}
		if err == nil {
			err = try.FeatureMisfit(h.RequiresOf)
		}
		if err != nil {
			ui.Invalid(w, err.Error(), help.String())
			continue
		}
		return strings.Join(fs, ","), nil
	}
}

// FormatMem shows MiB exactly, as runcfg.ParseMemory reads it back: "8 GiB",
// "9.5 GiB", else "1000 MiB".
func FormatMem(mib int) string {
	if mib%512 == 0 && mib >= 1024 {
		return strconv.FormatFloat(float64(mib)/1024, 'f', -1, 64) + " GiB"
	}
	return strconv.Itoa(mib) + " MiB"
}
