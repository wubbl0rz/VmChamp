package settings

import (
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Setup's engine row: ←→ through the engines container machines can run
// on here (engine.EngineChoices); a kind with none, Docker or Podman, is
// named in the note with why ("podman: not installed"). Picking another
// engine than the machine's makes it anew there (setup asks after the
// form).

// engineOption is an engine of h.Engines: one to pick, or (Missing, not
// recorded) a kind of engine that cannot be picked; down: the one s
// records, which does not answer now or does not take machines (kept, as
// it is the machine's; its kind's Missing says why).
type engineOption struct {
	engine.Candidate
	down bool
}

// pickable tells whether the option can be picked.
func (o engineOption) pickable() bool { return o.Host != "" }

// engineOptions are h.Engines for s, with the one s records in its kind's
// place if it is not among them (down: instead of its kind's Missing
// one, or before its kind's engines).
func engineOptions(s *Settings, h Host) []engineOption {
	var opts []engineOption
	for _, c := range h.Engines {
		opts = append(opts, engineOption{Candidate: c})
	}
	if s.EngineHost == "" || engineAt(opts, s.EngineHost) >= 0 {
		return opts
	}
	rec := engineOption{Candidate: engine.Candidate{Endpoint: engine.RecordedEndpoint(s.Engine, s.EngineHost)}, down: true}
	kind := engine.KindOf(rec.Endpoint)
	i := slices.IndexFunc(opts, func(o engineOption) bool { return o.Kind == kind })
	switch {
	case i < 0:
		return append([]engineOption{rec}, opts...)
	case opts[i].Missing != "":
		rec.Missing = opts[i].Missing
		opts[i] = rec
		return opts
	}
	return slices.Insert(opts, i, rec)
}

// engineAt is the index of the option at host, -1 if none is.
func engineAt(opts []engineOption, host string) int {
	if host == "" {
		return -1
	}
	return slices.IndexFunc(opts, func(o engineOption) bool { return o.pickable() && engine.SameHost(o.Host, host) })
}

// pickEngine makes s record o and takes out the features that do not fit
// it (a rootless Podman engine's).
func (s *Settings) pickEngine(o engineOption, h Host) {
	s.Engine, s.EngineHost = o.Kind, o.Host
	s.dropMisfitFeatures(h)
}

// engineNote is what the engine row says beside o, the engine picked
// (nil: none), of n to pick, and why each of missing cannot be.
func engineNote(o *engineOption, n int, missing []engineOption) string {
	var parts []string
	switch {
	case o == nil && len(missing) == 0:
		parts = append(parts, "no engine for container machines answers here: vmchamp self status says what to do")
	case o == nil:
	case o.down && o.Missing != "":
		parts = append(parts, "at "+o.Host+", does not answer now: "+o.Missing)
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
		parts = append(parts, m.Kind+": "+m.Missing)
	}
	return strings.Join(parts, " · ")
}

// engineRow is the form's engine row, hidden for a vm: ←→ through the
// engines to pick; the note names a kind without one, with why.
func engineRow(s *Settings, h Host) ui.Row {
	var opts, missing []engineOption
	for _, o := range engineOptions(s, h) {
		if o.pickable() {
			opts = append(opts, o)
		} else {
			missing = append(missing, o)
		}
	}
	picked := func() *engineOption {
		if i := engineAt(opts, s.EngineHost); i >= 0 {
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
		Note:   func() string { return engineNote(picked(), len(opts), missing) },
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
			s.pickEngine(opts[stop(engineAt(opts, s.EngineHost), d, len(opts))], h)
		}
		r.Ends = func() (bool, bool) { return at(engineAt(opts, s.EngineHost), len(opts)) }
	}
	return r
}
