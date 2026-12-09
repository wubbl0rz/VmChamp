package settings

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Setup's engine row (and line-mode question) offers the answering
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

// parseEngine reads one of opts: its address, its kind (docker,
// podman) or the start of its name, if that names one alone.
func parseEngine(opts []engineOption, a string) (int, error) {
	a = strings.TrimSpace(a)
	if i := engineAt(opts, a); i >= 0 {
		return i, nil
	}
	low := strings.ToLower(a)
	var hits []int
	for i, o := range opts {
		if low != "" && (o.Kind == low || strings.HasPrefix(strings.ToLower(o.Name()), low)) {
			hits = append(hits, i)
		}
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	var names []string
	for _, o := range opts {
		names = append(names, o.String())
	}
	if len(hits) > 1 {
		return -1, fmt.Errorf("%q names more than one engine, type its address: %s", a, strings.Join(names, ", "))
	}
	return -1, fmt.Errorf("%q is no engine here: %s", a, strings.Join(names, ", "))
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

// engineHelp is the engine row's help: what it is, and why each engine
// not offered is not.
func engineHelp(n int, refused []engine.Candidate) string {
	var b strings.Builder
	b.WriteString("the container engine the machine runs on")
	if n > 1 {
		b.WriteString(", of those that answer here")
	}
	b.WriteString(". Another engine than its machine is on makes the machine anew there; setup asks first")
	for _, c := range refused {
		fmt.Fprintf(&b, ". Not offered: %s: %s", c, c.Refused)
	}
	return b.String()
}

// engineFormHelp is the engine row's help line: what it is, or, with
// engines not offered, why not (the note names them).
func engineFormHelp(refused []engine.Candidate) string {
	if len(refused) == 0 {
		return "the container engine the machine runs on; another one makes the machine anew"
	}
	var ls []string
	for _, c := range refused {
		ls = append(ls, fmt.Sprintf("%s: %s", c, c.Refused))
	}
	return "not offered: " + strings.Join(ls, "; ")
}

// engineRow is the form's engine row, hidden for a vm: ←→ through the
// engine options; typed: an address or a kind.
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
		Help:   engineFormHelp(refused),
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
		r.Set = func(a string) error {
			i, err := parseEngine(opts, a)
			if err == nil {
				s.pickEngine(opts, i, h)
			}
			return err
		}
	}
	return r
}

// askEngine is the engine row as a line-mode question: by number (Enter
// keeps s's), address or kind; with one engine, just a line naming it.
func askEngine(ctx context.Context, r *bufio.Reader, w io.Writer, s Settings, h Host) (Settings, error) {
	opts, refused := engineOptions(&s, h), refusedEngines(h)
	for _, c := range refused {
		ui.Sub(w, "engine %s not offered: %s", c, c.Refused)
	}
	switch len(opts) {
	case 0:
		ui.Sub(w, "engine none: %s", engineNote(nil, 0, nil))
		return s, nil
	case 1:
		s.pickEngine(opts, 0, h)
		ui.Sub(w, "engine %s: %s", opts[0].Name(), engineNote(&opts[0], 1, nil))
		return s, nil
	}
	fmt.Fprintln(w, "The container engines that answer here; the machine runs on the one picked:")
	for i, o := range opts {
		note := ""
		if o.down {
			note = ui.Aside("does not answer now")
		}
		fmt.Fprintf(w, "  %d  %s%s\n", i+1, o, note)
	}
	help := engineHelp(len(opts), refused)
	def := strconv.Itoa(max(engineAt(opts, s.EngineHost), 0) + 1)
	for {
		a, err := ui.Field(ctx, r, w, "engine", def, help)
		if err != nil {
			return s, err
		}
		i, err := parseEngine(opts, a)
		if n, nerr := strconv.Atoi(strings.TrimSpace(a)); nerr == nil {
			i, err = n-1, nil
			if n < 1 || n > len(opts) {
				err = fmt.Errorf("a number from 1 to %d", len(opts))
			}
		}
		if err != nil {
			ui.Invalid(w, err.Error(), help)
			continue
		}
		s.pickEngine(opts, i, h)
		return s, nil
	}
}
