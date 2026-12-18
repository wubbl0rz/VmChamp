package krun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// The control socket: a connection takes one JSON Request and gets one JSON
// reply. Like QMP's it lies in a 0700 directory, which is all that guards it.

// Requests.
const (
	ReqStatus    = "status"    // the vm runs
	ReqPowerdown = "powerdown" // presses the guest's power button
	ReqQuit      = "quit"      // ends the vm at once
	ReqStats     = "stats"     // Stats
)

// Request is what a client sends.
type Request struct{ Cmd string }

// Stats is what the vm's process uses.
type Stats struct {
	CPU      time.Duration // since it started, the guest's included
	MemBytes int64         // now, the guest's memory included
}

type reply struct {
	Err   string `json:",omitempty"`
	Stats *Stats `json:",omitempty"`
}

// controlWait bounds one exchange on the server.
const controlWait = 5 * time.Second

// Handler does what the control socket asks for. Quit does not return.
type Handler struct {
	Powerdown func() error
	Quit      func()
	Stats     func() (Stats, error)
}

// Listen listens on the control socket at path, replacing a stale one.
func Listen(path string) (net.Listener, error) {
	os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// Serve answers l's connections until it is closed.
func Serve(l net.Listener, h Handler) error {
	for {
		c, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			time.Sleep(100 * time.Millisecond) // out of files, say
			continue
		}
		go h.serve(c)
	}
}

func (h Handler) serve(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(controlWait))
	var req Request
	if err := json.NewDecoder(io.LimitReader(c, 4096)).Decode(&req); err != nil {
		return
	}
	var r reply
	var err error
	switch req.Cmd {
	case ReqStatus:
	case ReqPowerdown:
		err = h.Powerdown()
	case ReqStats:
		var st Stats
		if st, err = h.Stats(); err == nil {
			r.Stats = &st
		}
	case ReqQuit:
		json.NewEncoder(c).Encode(r)
		h.Quit()
		return
	default:
		err = fmt.Errorf("unknown request %q", req.Cmd)
	}
	if err != nil {
		r.Err = err.Error()
	}
	json.NewEncoder(c).Encode(r)
}

// Do sends cmd to the control socket at path. It returns stats for ReqStats.
func Do(ctx context.Context, path, cmd string) (Stats, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return Stats{}, err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if err := json.NewEncoder(c).Encode(Request{cmd}); err != nil {
		return Stats{}, errors.Join(ctx.Err(), err)
	}
	var r reply
	if err := json.NewDecoder(io.LimitReader(c, 1<<16)).Decode(&r); err != nil {
		return Stats{}, fmt.Errorf("%s: no answer: %w", cmd, errors.Join(ctx.Err(), err))
	}
	if r.Err != "" {
		return Stats{}, fmt.Errorf("%s: %s", cmd, r.Err)
	}
	if cmd != ReqStats {
		return Stats{}, nil
	}
	if r.Stats == nil {
		return Stats{}, fmt.Errorf("%s: an empty answer", cmd)
	}
	return *r.Stats, nil
}
