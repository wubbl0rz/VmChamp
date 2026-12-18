package settings

import (
	"cmp"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Setup's engine row: ←→ through Docker's and Podman's engines
// (engine.EngineChoices); a kind with none that takes container machines
// is grey, with why ("podman not installed") and what to do in the help
// line, and is not saved. Picking another engine than the machine's makes
// it anew there (setup asks after the form).

// engineOption is an engine of h.Engines: one to save, or (Missing, not
// recorded) a kind of engine that cannot be saved; down: the one s
// records, which does not answer now or does not take machines (kept, as
// it is the machine's; its kind's Missing says why).
type engineOption struct {
	engine.Candidate
	down bool
}

// usable tells whether the option can be saved: an engine, not a Missing kind.
func (o engineOption) usable() bool { return o.Host != "" }

// engineOptions are h.Engines for s, with the one s records in its kind's
// place if it is not among them (down: instead of its kind's Missing
// one, or before its kind's engines).
func engineOptions(s *Settings, h Host) []engineOption {
	var opts []engineOption
	for _, c := range h.Engines {
		opts = append(opts, engineOption{Candidate: c})
	}
	if s.EngineHost == "" || engineAt(opts, s) >= 0 {
		return opts
	}
	rec := engineOption{Candidate: engine.Candidate{Endpoint: engine.RecordedEndpoint(s.Engine, s.EngineHost)}, down: true}
	kind := engine.KindOf(rec.Endpoint)
	i := slices.IndexFunc(opts, func(o engineOption) bool { return o.Kind == kind })
	switch {
	case i < 0:
		return append([]engineOption{rec}, opts...)
	case opts[i].Missing != "":
		rec.Missing, rec.Hint = opts[i].Missing, opts[i].Hint
		opts[i] = rec
		return opts
	}
	return slices.Insert(opts, i, rec)
}

// engineAt is the index of the option s records: the engine at its
// EngineHost, or with none the Missing one of its Engine (picked on the
// row, never saved); -1 if none is.
func engineAt(opts []engineOption, s *Settings) int {
	if s.EngineHost == "" {
		if s.Engine == "" {
			return -1
		}
		return slices.IndexFunc(opts, func(o engineOption) bool { return !o.usable() && o.Kind == s.Engine })
	}
	return slices.IndexFunc(opts, func(o engineOption) bool { return o.usable() && engine.SameHost(o.Host, s.EngineHost) })
}

// pickEngine makes s record o (a Missing one: its kind, no host) and
// takes out the features that do not fit it (a rootless Podman engine's).
func (s *Settings) pickEngine(o engineOption, h Host) {
	s.Engine, s.EngineHost = o.Kind, o.Host
	s.dropMisfitFeatures(h)
}

// engineNote is what the engine row says beside o, the option picked
// (nil: none), of n to pick, and the kinds of missing.
func engineNote(o *engineOption, n int, missing []engineOption) string {
	var parts []string
	switch {
	case o == nil && n == 0:
		parts = append(parts, "no engine for container machines answers here")
	case o == nil:
	case !o.usable():
		return o.Missing
	case o.down && o.Missing != "":
		parts = append(parts, "at "+o.Host+", "+o.Missing)
	case o.down:
		parts = append(parts, "at "+o.Host+", does not answer now")
	case o.Named():
		parts = append(parts, "at "+o.Host+" ("+o.Source+")")
	case n == 1 && len(missing) == 0:
		parts = append(parts, "at "+o.Host+", the only one here")
	default:
		parts = append(parts, "at "+o.Host)
	}
	for _, m := range missing {
		parts = append(parts, m.Name()+" "+m.Missing)
	}
	return strings.Join(parts, " · ")
}

// engineRow is the form's engine row, hidden for a vm: ←→ through all
// engine options. A Missing one is grey (ui.Row.Unusable): the help line
// says why and what to do, and the form does not save it.
func engineRow(s *Settings, h Host) ui.Row {
	opts := engineOptions(s, h)
	var missing []engineOption
	n := 0
	for _, o := range opts {
		if o.usable() {
			n++
		} else {
			missing = append(missing, o)
		}
	}
	// grey is the Missing option picked on the row: s records only its
	// kind, and a kind may have several (two apps not running).
	grey := -1
	idx := func() int {
		if grey >= 0 && s.EngineHost == "" && s.Engine == opts[grey].Kind {
			return grey
		}
		return engineAt(opts, s)
	}
	picked := func() *engineOption {
		if i := idx(); i >= 0 {
			return &opts[i]
		}
		return nil
	}
	r := ui.Row{
		Label: "engine",
		Value: func() string {
			if o := picked(); o != nil {
				return o.Name()
			}
			return "none"
		},
		Note: func() string { return engineNote(picked(), n, missing) },
		Unusable: func() string {
			if o := picked(); o != nil && !o.usable() {
				return cmp.Or(o.Hint, o.Kind+" "+o.Missing)
			}
			return ""
		},
		Hidden: func() bool { return !s.OnEngine() },
		Values: func() []string {
			vs := []string{"none"}
			for _, o := range opts {
				vs = append(vs, o.Name())
			}
			return vs
		},
	}
	if len(opts) > 1 {
		r.Move = func(d int) {
			i := stop(idx(), d, len(opts))
			grey = -1
			if !opts[i].usable() {
				grey = i
			}
			s.pickEngine(opts[i], h)
		}
		r.Ends = func() (bool, bool) { return at(idx(), len(opts)) }
	}
	return r
}
