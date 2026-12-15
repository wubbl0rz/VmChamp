package bridge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// forwardWait is how long a new forward's ssh may take to listen.
var forwardWait = 3 * time.Second

// forward is one running forward: an ssh -L to the machine's port.
type forward struct {
	port    int // in the machine
	host    int // on the host
	cmd     *exec.Cmd
	release func()        // its claim of the host port (Config.Claim)
	done    chan struct{} // closed once the ssh has ended
}

// forwardOp serves a forward, unforward or forwards request; text is
// what forwards lists, and forward of the forwards it asked for.
func (s *server) forwardOp(req Request) (text string, err error) {
	switch req.Op {
	case "forward":
		err = s.startForwards(req.Fwds)
		if err == nil {
			text = s.forwardLines(req.Fwds)
		}
	case "unforward":
		err = s.unforward(req.Fwds)
	default:
		text = s.listForwards()
	}
	return text, err
}

// forwardLines is a line "<hostport> <port> <url>" for each of fwds, as
// listForwards.
func (s *server) forwardLines(fwds []Fwd) string {
	var b strings.Builder
	for _, fw := range fwds {
		fmt.Fprintf(&b, "%d %d %s\n", fw.HostPort, fw.Port, ForwardURL(s.c.Name, fw.HostPort))
	}
	return b.String()
}

// noteForwards tells Config.OnForwards the forwards there are now.
func (s *server) noteForwards() {
	if s.c.OnForwards == nil {
		return
	}
	// In order: two changes at once must not tell the older list last.
	s.fwdNoteMu.Lock()
	defer s.fwdNoteMu.Unlock()
	s.c.OnForwards(s.forwardList())
}

// forwardList is the forwards, by host port.
func (s *server) forwardList() []Fwd {
	s.fwdMu.Lock()
	defer s.fwdMu.Unlock()
	fws := make([]Fwd, 0, len(s.fwds))
	for h, f := range s.fwds {
		fws = append(fws, Fwd{Port: f.port, HostPort: h})
	}
	slices.SortFunc(fws, func(a, b Fwd) int { return a.HostPort - b.HostPort })
	return fws
}

// culprits is the error that names what went wrong with some of n
// forwards: then none of them is set up or stopped.
func culprits(bad []string, n int) error {
	msg := strings.Join(bad, "; ")
	if n > 1 {
		msg += " · nothing changed"
	}
	return errors.New(msg)
}

// startForwards forwards each localhost:HostPort to Port of the machine,
// unless it already does, all or none: it fails, naming each culprit,
// if a host port forwards another port or is taken, or one of the ssh
// does not come up.
func (s *server) startForwards(fwds []Fwd) error {
	if s.c.Forward == nil {
		return errors.New("this vmchamp forwards no ports")
	}
	var bad []string
	var todo []Fwd
	s.fwdMu.Lock()
	for _, fw := range fwds {
		f, ok := s.fwds[fw.HostPort]
		switch {
		case ok && f.port == fw.Port:
		case ok:
			bad = append(bad, fmt.Sprintf("localhost:%d already forwards port %d; vmchamp-forward --stop %d first", fw.HostPort, f.port, fw.HostPort))
		default:
			todo = append(todo, fw)
		}
	}
	n := len(s.fwds)
	s.fwdMu.Unlock()
	if bad != nil {
		return culprits(bad, len(fwds))
	}
	if n+len(todo) > MaxForwards {
		return fmt.Errorf("that would be more than %d forwards, stop some first", MaxForwards)
	}
	// Each port is claimed (Config.Claim) before its ssh listens: from
	// then on no netd's host alias reaches it (netd looks once more
	// after its dial). releases are the claims not handed to a forward
	// yet.
	releases := make([]func(), len(todo))
	releaseAll := func() {
		for _, r := range releases {
			if r != nil {
				r()
			}
		}
	}
	// Checked here, as ssh would only say so in its log;
	// ExitOnForwardFailure still catches a port taken in between.
	for i, fw := range todo {
		if what := keptFor(fw.HostPort); what != "" {
			s.log.requestf("not forwarding %d to localhost:%d: kept for %s", fw.Port, fw.HostPort, what)
			bad = append(bad, fmt.Sprintf("localhost:%d is reserved for %s on the host; give another as HOSTPORT:%d", fw.HostPort, what, fw.Port))
			continue
		}
		if err := hostPortFree(fw.HostPort); err != nil {
			s.log.requestf("not forwarding %d to localhost:%d: %v", fw.Port, fw.HostPort, err)
			bad = append(bad, fmt.Sprintf("localhost:%d is taken on the host", fw.HostPort))
			continue
		}
		if s.c.Claim != nil {
			r, err := s.c.Claim(fw.HostPort)
			if err != nil {
				s.log.requestf("not forwarding %d to localhost:%d: %v", fw.Port, fw.HostPort, err)
				bad = append(bad, fmt.Sprintf("localhost:%d is taken by a forward of another vmchamp machine", fw.HostPort))
				continue
			}
			releases[i] = r
		}
	}
	if bad != nil {
		releaseAll()
		return culprits(bad, len(fwds))
	}
	if len(todo) == 0 {
		return nil
	}
	if !s.opens.allow(s.now()) {
		releaseAll()
		return errors.New("too many requests, try again in a moment")
	}
	started := make([]*forward, 0, len(todo))
	// undo ends what this request started (their claims go with them)
	// and lets go of the other claims.
	undo := func() {
		for _, f := range started {
			f.cmd.Process.Kill()
			<-f.done
		}
		releaseAll()
	}
	for i, fw := range todo {
		release := releases[i]
		if release == nil {
			release = func() {}
		}
		f, err := s.launch(fw, release)
		if err != nil {
			undo()
			return culprits([]string{err.Error()}, len(fwds))
		}
		releases[i] = nil // the forward's now
		started = append(started, f)
	}
	// Not a dial: ssh would pass that on to the machine's port, and the
	// server there would get a connection of nobody's.
	up := make([]bool, len(started))
	for deadline := time.Now().Add(forwardWait); ; {
		all := true
		for i, f := range started {
			if !up[i] {
				up[i] = listening(f.host)
				all = all && up[i]
			}
		}
		if all {
			for _, f := range started {
				s.log.requestf("forwarding %d to localhost:%d (%s)", f.port, f.host, ForwardURL(s.c.Name, f.host))
			}
			s.noteForwards()
			return nil
		}
		for i, f := range started {
			select {
			case <-f.done:
				if !up[i] {
					bad = append(bad, fmt.Sprintf("could not forward to localhost:%d; vmchamp logs --bridge on the host says why", f.host))
				}
			default:
			}
		}
		if bad == nil && time.Now().After(deadline) {
			for i, f := range started {
				if !up[i] {
					bad = append(bad, fmt.Sprintf("the forward to localhost:%d did not come up", f.host))
				}
			}
		}
		if bad != nil {
			undo()
			return culprits(bad, len(fwds))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// launch starts the ssh of forward fw, which ends it on its own when it
// ends; release, its claim of the host port, goes then.
func (s *server) launch(fw Fwd, release func()) (*forward, error) {
	spec := fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", fw.HostPort, fw.Port)
	argv := s.c.Forward(spec)
	cmd := exec.CommandContext(s.fwdCtx, argv[0], argv[1:]...)
	cmd.Stderr = &stderrLog{log: s.log, left: stderrMax}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		s.log.requestf("starting %s: %v", argv[0], err)
		return nil, errors.New("cannot start ssh on the host; vmchamp logs --bridge there says why")
	}
	f := &forward{port: fw.Port, host: fw.HostPort, cmd: cmd, release: release, done: make(chan struct{})}
	s.fwdMu.Lock()
	s.fwds[fw.HostPort] = f
	s.fwdMu.Unlock()
	go func() {
		err := cmd.Wait()
		s.log.requestf("forward of %d to localhost:%d ended: %v", fw.Port, fw.HostPort, err)
		s.fwdMu.Lock()
		if s.fwds[fw.HostPort] == f {
			delete(s.fwds, fw.HostPort)
		}
		s.fwdMu.Unlock()
		// Its listener is closed: the port is no forward any more.
		f.release()
		// Before done: Run ends only after the last note.
		s.noteForwards()
		close(f.done)
	}()
	return f, nil
}

// hostPortFree tells whether port is free on the host's loopback, IPv4
// and IPv6: a service on [::1] alone (whose localhost clients may fall
// back to 127.0.0.1) keeps its port too, else the machine could take its
// clients' passwords. A host without IPv6 has no [::1] to guard.
func hostPortFree(port int) error {
	for _, ip := range []string{"127.0.0.1", "::1"} {
		ln, err := net.Listen("tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
		if err != nil {
			if ip == "::1" && !errors.Is(err, syscall.EADDRINUSE) {
				continue // no IPv6 loopback
			}
			return err
		}
		ln.Close()
	}
	return nil
}

// unforward ends the forwards of the host ports of fwds, all or none:
// it fails, naming them, if any is not forwarded.
func (s *server) unforward(fwds []Fwd) error {
	var bad []string
	var fs []*forward
	s.fwdMu.Lock()
	for _, fw := range fwds {
		if f, ok := s.fwds[fw.HostPort]; ok {
			fs = append(fs, f)
		} else {
			bad = append(bad, fmt.Sprintf("localhost:%d is not forwarded", fw.HostPort))
		}
	}
	s.fwdMu.Unlock()
	if bad != nil {
		return culprits(bad, len(fwds))
	}
	for _, f := range fs {
		f.cmd.Process.Kill()
	}
	for _, f := range fs {
		<-f.done
	}
	return nil
}

// listForwards is a line "<hostport> <port> <url>" per forward, by host
// port (url: ForwardURL); "" for none.
func (s *server) listForwards() string {
	return s.forwardLines(s.forwardList())
}

// stopForwards ends all forwards (cancel kills their ssh) and waits for
// them.
func (s *server) stopForwards(cancel context.CancelFunc) {
	cancel()
	s.fwdMu.Lock()
	fs := make([]*forward, 0, len(s.fwds))
	for _, f := range s.fwds {
		fs = append(fs, f)
	}
	s.fwdMu.Unlock()
	for _, f := range fs {
		<-f.done
	}
}
