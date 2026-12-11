package settings

import (
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Setup's engine row offers the answering
// engines container machines can run on; refused ones are named with why.
// Picking another engine than the machine's makes it anew there (setup asks
// after the form).

// engineOption is an engine the row offers; down: the one s records,
// which does not answer now (kept, as it is the machine's).
type engineOption struct {
	engine.Candidate
	down bool
}

// engineOptions are the engines setup offers for s on h: the unrefused
// h.Engines, preceded by the one s records if it is not among them (down,
// or refused: it stays the value until another is picked).
func engineOptions(s *Settings, h Host) []engineOption {
	var opts []engineOption
	for _, c := range h.Engines {
		if c.Refused == "" {
			opts = append(opts, engineOption{Candidate: c})
		}
	}
	if s.EngineHost == "" || slices.ContainsFunc(opts, func(o engineOption) bool { return engine.SameHost(o.Host, s.EngineHost) }) {
		return opts
	}
	rec := engineOption{Candidate: engine.Candidate{Endpoint: engine.RecordedEndpoint(s.Engine, s.EngineHost)}, down: true}
	if i := h.engineIndex(s.EngineHost); i >= 0 {
		rec = engineOption{Candidate: h.Engines[i]}
	}
	return append([]engineOption{rec}, opts...)
}

// refusedEngines are the engines of h that answer but are not offered.
func refusedEngines(h Host) []engine.Candidate {
	return slices.DeleteFunc(slices.Clone(h.Engines), func(c engine.Candidate) bool { return c.Refused == "" })
}

// engineAt is the index of the option at host, -1 if none is.
func engineAt(opts []engineOption, host string) int {
	if host == "" {
		return -1
	}
	return slices.IndexFunc(opts, func(o engineOption) bool { return engine.SameHost(o.Host, host) })
}

// pickEngine makes s record opts[i] and takes out the features that do
// not fit it (a rootless Podman engine's).
func (s *Settings) pickEngine(opts []engineOption, i int, h Host) {
	s.Engine, s.EngineHost = opts[i].Kind, opts[i].Host
	s.dropMisfitFeatures(h)
}

// engineNote is what the engine row says beside o, the engine picked
// (nil: none), of n offered.
func engineNote(o *engineOption, n int, refused []engine.Candidate) string {
	var parts []string
	switch {
	case o == nil:
		parts = append(parts, "no engine for container machines answers here: vmchamp self status says what to do")
	case o.down:
		parts = append(parts, "at "+o.Host+", does not answer now")
	case o.Refused != "":
		parts = append(parts, "at "+o.Host+", not for container machines")
	case n == 1:
		parts = append(parts, "at "+o.Host+", the only one here")
	default:
		parts = append(parts, "at "+o.Host)
	}
	if len(refused) > 0 {
		var names []string
		for _, c := range refused {
			names = append(names, c.Name())
		}
		parts = append(parts, "not offered: "+strings.Join(names, ", "))
	}
	return strings.Join(parts, " · ")
}

// engineRow is the form's engine row, hidden for a vm: ←→ through the
// engine options.
func engineRow(s *Settings, h Host) ui.Row {
	opts, refused := engineOptions(s, h), refusedEngines(h)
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
		Note:   func() string { return engineNote(picked(), len(opts), refused) },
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
			s.pickEngine(opts, stop(engineAt(opts, s.EngineHost), d, len(opts)), h)
		}
		r.Ends = func() (bool, bool) { return at(engineAt(opts, s.EngineHost), len(opts)) }
	}
	return r
}
