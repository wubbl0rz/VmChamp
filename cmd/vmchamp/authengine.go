package main

// The login machine as a container lives on the engine its settings
// record. When that engine does not answer (on a Mac: OrbStack or Colima
// quit while Docker Desktop runs), the login machine is not gone: it is
// not made a second time, no new login is asked for, and the status, a
// renewal and the commands say which engine to start.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// loginEngineWait bounds the question to the login machine's engine.
const loginEngineWait = 10 * time.Second

// loginEngineError: the login machine's engine ep does not answer (err).
type loginEngineError struct {
	ep  engine.Endpoint
	err error
}

// engineName names the engine: "OrbStack", "podman at unix://…".
func (e *loginEngineError) engineName() string {
	return cmp.Or(engine.Product(e.ep.Host), engine.Describe(e.ep))
}

// notRunning tells whether nothing listens at the engine's socket.
func (e *loginEngineError) notRunning() bool {
	return errors.Is(e.err, fs.ErrNotExist) || errors.Is(e.err, syscall.ECONNREFUSED) ||
		strings.Contains(e.err.Error(), "no such file or directory") || strings.Contains(e.err.Error(), "connection refused")
}

// state is the engine's in a few words.
func (e *loginEngineError) state() string {
	if e.notRunning() {
		return "not running"
	}
	return "does not answer"
}

func (e *loginEngineError) what() string {
	s := fmt.Sprintf("the login machine %s is on %s, which ", authName, e.engineName())
	if e.notRunning() {
		return s + "is not running"
	}
	return s + "does not answer (" + engine.DownReason(e.err) + ")"
}

// fix is the command that starts the engine, "" if none is known.
func (e *loginEngineError) fix() string {
	if engine.PermissionDenied(e.err) {
		return ""
	}
	cmd, _ := strings.CutPrefix(engine.StartHint(e.ep), "start it: ")
	if cmd == engine.StartHint(e.ep) {
		return ""
	}
	return cmd
}

func (e *loginEngineError) Error() string {
	if e.fix() == "" {
		return e.what()
	}
	return e.what() + ": " + ui.Cyan(e.fix())
}

func (e *loginEngineError) Unwrap() error { return e.err }

// loginEngine is the engine the login machine's settings record; false for
// a vm, or without settings.
func loginEngine(p *project.Project) (engine.Endpoint, bool) {
	path, err := p.SettingsFile()
	if err != nil {
		return engine.Endpoint{}, false
	}
	s, err := settings.Load(path)
	if err != nil || s == nil || !s.OnEngine() || s.EngineHost == "" {
		return engine.Endpoint{}, false
	}
	return engine.RecordedEndpoint(s.Engine, s.EngineHost), true
}

// findLogin is findVM for the login machine p: on the engine its settings
// record, whichever this run uses; a loginEngineError when that one does
// not answer.
func findLogin(ctx context.Context, p *project.Project) (*engine.Machine, error) {
	ep, ok := loginEngine(p)
	if !ok {
		return findVM(ctx, p, savedBackend(p), io.Discard)
	}
	ectx, cancel := context.WithTimeout(ctx, loginEngineWait)
	defer cancel()
	b := engine.BackendOf(&engine.Machine{Backend: engine.BackendContainer, Engine: ep})
	m, err := b.VM(ectx, io.Discard, p.VM())
	if err == nil && m == nil {
		// That socket may lead to another engine by now
		// (/var/run/docker.sock): look on the others.
		m, _ = findVM(ctx, p, savedBackend(p), io.Discard)
		return m, nil
	}
	if _, down := engine.DownEndpoint(err); down && ctx.Err() == nil {
		return nil, &loginEngineError{ep: ep, err: err}
	}
	return m, err
}

// loginProblem adds what is wrong with the login machine (err of
// authMachine: its name is taken, its engine does not answer) to r, once,
// and tells whether err is that: the status goes on without the machine.
func loginProblem(r *authReport, err error) bool {
	kind, what, fix := "", "", ""
	if e, ok := errors.AsType[*loginTakenError](err); ok {
		kind, what, fix = ui.KindError, e.what(), e.fix()
	} else if e, ok := errors.AsType[*loginEngineError](err); ok {
		kind, what, fix = ui.KindWarning, e.what()+" · no login is renewed meanwhile", e.fix()
	} else {
		return false
	}
	if !slices.ContainsFunc(r.problems, func(p authProblem) bool { return p.what == what }) {
		r.add(kind, what, fix)
	}
	return true
}

// loginMachineRow is the login machine in a status: m, or err of
// authMachine (loginProblem). renews: there is a login it starts for.
func loginMachineRow(p *project.Project, m *engine.Machine, err error, renews bool) string {
	aside := func(as ...string) string {
		s := authName
		for _, a := range as {
			s += ui.Aside(a)
		}
		return s
	}
	if e, ok := errors.AsType[*loginEngineError](err); ok {
		return aside("on "+e.engineName(), e.state())
	}
	switch {
	case m == nil && err == nil && hasSettings(p):
		return aside("gone")
	case m == nil:
		return aside("not made yet")
	case m.State == "running":
		return aside(m.State, "stops after the renewal")
	case !renews:
		return aside(m.State) // it starts for the next login
	}
	return aside(m.State, "starts to renew")
}

// failWhat is " · what" of a failing renewal for the status; "" when err of
// authMachine is an engine that does not answer: loginProblem said it.
func failWhat(err error, what string) string {
	if _, ok := errors.AsType[*loginEngineError](err); ok {
		return ""
	}
	return " · " + what
}

// loginGone adds to r that the login machine is gone although there is a
// login of tool to renew.
func loginGone(r *authReport, p *project.Project, tool string, m *engine.Machine, err error, have bool) {
	if m == nil && err == nil && have {
		r.add(ui.KindWarning, "the login machine "+authName+" is gone: the login of "+tool+" is not renewed", "vmchamp auth "+tool+" login · makes it again")
	}
}
