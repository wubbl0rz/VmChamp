package settings

import (
	"slices"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Setup's engine row opens a list of Docker's and Podman's engines
// (engine.EngineChoices): those container machines can run on to pick,
// a kind with none grey with why ("podman  not installed"). Picking
// another engine than the machine's makes it anew there (setup asks
// after the form).

// engineOption is a line of the engine list: an engine to pick, or
// (Missing, not recorded) a kind of engine that cannot be picked; down:
// the one s records, which does not answer now or does not take machines
// (kept, as it is the machine's; its kind's Missing says why).
type engineOption struct {
	engine.Candidate
	down bool
}

// pickable tells whether the option can be picked.
func (o engineOption) pickable() bool { return o.Host != "" }

// engineOptions are the lines of the engine list for s on h: h.Engines,
// with the one s records in its kind's place if it is not among them
// (down: instead of its kind's Missing line, or before its kind's
// engines).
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
// (nil: none), of n that can be picked.
func engineNote(o *engineOption, n int) string {
	switch {
	case o == nil:
		return "no engine for container machines answers here: vmchamp self status says what to do"
	case o.down && o.Missing != "":
		return "at " + o.Host + ", does not answer now · " + o.Missing
	case o.down:
		return "at " + o.Host + ", does not answer now"
	case n == 1:
		return "at " + o.Host + ", the only one here"
	}
	return "at " + o.Host
}

// optionNote is what the list says beside o.
func optionNote(o engineOption) string {
	switch {
	case o.down && o.Missing != "":
		return "at " + o.Host + " · " + o.Missing
	case o.down:
		return "at " + o.Host + ", does not answer now"
	case o.Named():
		return "at " + o.Host + " · " + o.Source
	}
	return "at " + o.Host
}

// engineRow is the form's engine row, hidden for a vm: a list of the
// engine options, each yes (picked) or no at the left; one that cannot
// be picked is grey with why.
func engineRow(s *Settings, h Host) ui.Row {
	opts := engineOptions(s, h)
	n := 0
	for _, o := range opts {
		if o.pickable() {
			n++
		}
	}
	picked := func() *engineOption {
		if i := engineAt(opts, s.EngineHost); i >= 0 {
			return &opts[i]
		}
		return nil
	}
	var sub []ui.Row
	for _, o := range opts {
		r := ui.Row{
			Label:  o.Name(),
			Lead:   true,
			Values: yesNoValues,
		}
		if !o.pickable() {
			r.Value = func() string { return "no" }
			r.Locked = func() string { return o.Missing }
			sub = append(sub, r)
			continue
		}
		on := func() bool { return engine.SameHost(o.Host, s.EngineHost) }
		r.Value = func() string { return yesNo(on()) }
		r.Note = func() string { return optionNote(o) }
		// One is always picked: picking one unpicks the other.
		r.Move = func(int) {
			if !on() {
				s.pickEngine(o, h)
			}
		}
		sub = append(sub, r)
	}
	return ui.Row{
		Label: "engine",
		Value: func() string {
			if o := picked(); o != nil {
				return o.Name()
			}
			return "none"
		},
		Note:   func() string { return engineNote(picked(), n) },
		Hidden: func() bool { return !s.OnEngine() },
		Sub:    sub,
	}
}
