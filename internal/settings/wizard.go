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
	"github.com/wubbl0rz/VmChamp/internal/guest"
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
	s.Fit(h) // saved on a bigger host, or edited by hand
	s.TakeHost(h)
	return s
}

// Ask is the line-mode setup dialog: it asks on w, reads answers from r
// and returns the new settings, proposing Proposal's. It asks what the form
// shows on top; the advanced settings stay as Proposal has them, except that
// size custom asks cpus and memory. Ctrl+C (ctx done) ends it with ctx's
// error.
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
	if s.OnEngine() && h.Engine {
		var err error
		if s, err = askEngine(ctx, r, w, s, h); err != nil {
			return s, err
		}
	}
	d, err := askDistro(ctx, r, w, s)
	if err != nil {
		return s, err
	}
	s.Distro = d.Name
	if sz := s.Sizes(); sz.Has(engine.SizeCPUs) || sz.Has(engine.SizeMemory) {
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
// gets one of backend's networks (Caps.Networks, vsock); while the
// machine runs also MODE-until-stop, like the form: network stays def,
// until is MODE (Settings.NetworkUntilStop).
func askNetwork(ctx context.Context, r *bufio.Reader, w io.Writer, backend string, vsock, running bool, def string) (network, until string, err error) {
	ns := engine.CapsOf(backend).Networks(vsock)
	help := networkHelp
	if n := engine.ClosedNeeds(backend, vsock); n != "" {
		// The form shows it as the row's note; the line mode has none.
		help += " · on " + backend + ", " + n + " (vmchamp self status)"
	}
	if vs := untilStopValues(ns); running && len(vs) > 0 {
		help += " · " + strings.Join(vs, ", ") + ": the running machine only, until it stops"
	}
	for {
		a, err := ui.Field(ctx, r, w, "network", def, help)
		if err != nil {
			return "", "", err
		}
		mode, ok := ParseUntilStop(a)
		switch {
		case ok && !running:
			ui.Invalid(w, fmt.Sprintf("%s-until-stop only while the machine runs; %s saves it for every start", mode, mode), help)
		case ok && !slices.Contains(ns, mode):
			ui.Invalid(w, fmt.Sprintf("%s has no network %s", backend, mode), help)
		case ok && mode == def:
			// Its own mode: nothing to switch until stop.
			return def, "", nil
		case ok:
			return def, mode, nil
		default:
			n, err := parseNetwork(backend, vsock, a)
			if err == nil {
				return n, "", nil
			}
			ui.Invalid(w, err.Error(), help)
		}
	}
}

// parseNetwork reads the name of one of backend's networks
// (Caps.Networks, vsock).
func parseNetwork(backend string, vsock bool, a string) (string, error) {
	a = strings.ToLower(strings.TrimSpace(a))
	ns := engine.CapsOf(backend).Networks(vsock)
	switch {
	case slices.Contains(ns, a):
		return a, nil
	case engine.IsolatedNetwork(a) && engine.ClosedNeeds(backend, vsock) != "":
		return "", fmt.Errorf("%s: %s", engine.ClosedNeeds(backend, vsock), strings.Join(ns, ", "))
	}
	return "", fmt.Errorf("%q is not a network: %s", a, strings.Join(ns, ", "))
}

// UntilStopSuffix makes a network value for the running machine only,
// until it stops: internet-until-stop (Settings.NetworkUntilStop).
const UntilStopSuffix = "-until-stop"

// UntilStopModes are the modes a running machine can have until it stops.
var UntilStopModes = []string{engine.NetInternet, engine.NetAll}

// ParseUntilStop: "internet-until-stop" is internet, true; any other
// value false.
func ParseUntilStop(v string) (string, bool) {
	mode, ok := strings.CutSuffix(strings.ToLower(strings.TrimSpace(v)), UntilStopSuffix)
	return mode, ok && slices.Contains(UntilStopModes, mode)
}

// untilStopOffered: a machine running in mode saved can switch until it
// stops; never out of closed (engine.LiveNetwork).
func untilStopOffered(h Host, saved string) bool {
	return h.Running && !engine.IsolatedNetwork(saved)
}

// untilStopValues are the network values of UntilStopModes in ns.
func untilStopValues(ns []string) []string {
	var vs []string
	for _, m := range UntilStopModes {
		if slices.Contains(ns, m) {
			vs = append(vs, m+UntilStopSuffix)
		}
	}
	return vs
}

// fixNetwork makes s's Network one its Backend offers (with vsock or
// not): none, or closed for a vm without vsock, becomes the
// backend's default.
func (s *Settings) fixNetwork(vsock bool) {
	ns := engine.CapsOf(s.Backend).Networks(vsock)
	if !slices.Contains(ns, s.Network) {
		s.Network = engine.DefaultNetwork(s.Backend)
	}
	if !slices.Contains(ns, s.NetworkUntilStop) {
		s.NetworkUntilStop = ""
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
		fmt.Fprintf(w, "               %d) %-8s %s, %s\n", i+1, p.Name, cpusCount(p.CPUs), FormatMem(p.MemMiB))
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

// askRest asks network, sudo and features, proposing s's answers.
func askRest(ctx context.Context, r *bufio.Reader, w io.Writer, s Settings, h Host) (Settings, error) {
	var err error
	if s.Network, s.NetworkUntilStop, err = askNetwork(ctx, r, w, s.Backend, h.Vsock, untilStopOffered(h, s.Network), s.Network); err != nil {
		return s, err
	}
	sudo, err := ui.FieldYes(ctx, r, w, "sudo", !s.NoSudo, SudoHelp(s.Backend, h.onEngineOf(&s)))
	if err != nil {
		return s, err
	}
	if s.NoSudo = !sudo; s.NoSudo {
		s.dropGroupFeatures(h)
	}
	if len(h.Features) > 0 {
		s.dropMisfitFeatures(h)
		s.Features, err = askFeatures(ctx, r, w, h, s)
	}
	return s, err
}

// askFeatures asks for the features, proposing s's, until the names typed
// are h.Features that fit together (NoSudoConflict, FeatureMisfit,
// NestedContainersMisfit). Nothing is switched on for one.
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
		if why := c.Requires.Possible(s.Machine(), h.RequiresOf); why != "" {
			yours += " (not here: " + why + ")"
		} else if why := h.engineMisfit(&s, c.Requires); why != "" {
			yours += " (not here: " + why + ")"
		} else if why := c.Requires.Missing(alone, h.RequiresOf); why != "" {
			yours += " (" + why + ")"
		}
		// Not with others here (either's unfit): "not with docker on alma8".
		for _, o := range h.Features {
			if o.Name == c.Name || strings.Contains(yours, "(not here: ") {
				continue
			}
			beside := alone
			beside.Features = []string{o.Name}
			if why, _, _ := strings.Cut(guest.ClashWith(c.Name, beside, h.RequiresOf), ": "); why != "" {
				yours += " (" + why + ")"
			}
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
		if err == nil {
			err = try.NestedContainersMisfit(h.RequiresOf, h.onEngineOf(&s).EngineCaps)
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
