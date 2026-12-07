package fork

import (
	"errors"
	"fmt"
	"io"
)

// ErrNoReceiver: the target answered nothing, or not as a vmchamp that
// knows fork (none there, an older one, a shell that printed
// something).
var ErrNoReceiver = errors.New("no answer from vmchamp on the target")

// Send is the source's end: it sends m to the target (out: what the
// target reads; in: what it answers), and after the target's ok
// (onPlan sees its notes first) each of m.Parts from its dir in trees
// (part name → dir), and returns the target's last reply. A refusal is
// a *RemoteError. progress, if not nil, gets the bytes of all parts
// sent so far.
func Send(in io.Reader, out io.Writer, m *Manifest, trees map[string]string, onPlan func(Reply), progress func(int64)) (Reply, error) {
	br := asBuffered(in)
	m.Proto = Proto
	for _, pt := range m.Parts {
		if trees[pt.Name] == "" {
			return Reply{}, fmt.Errorf("no tree for the part %s", pt.Name)
		}
	}
	if err := writeHello(out); err != nil {
		return Reply{}, err
	}
	if err := writeLine(out, m); err != nil {
		return Reply{}, err
	}
	r, err := reply(br)
	if err != nil {
		return r, err
	}
	if onPlan != nil {
		onPlan(r)
	}
	if len(m.Parts) == 0 {
		return reply(br)
	}
	// The target's last answer may come while a part still goes (it
	// failed, or is gone): then sending stops, out is closed if it can
	// be (a write blocked on it ends).
	type answer struct {
		r   Reply
		err error
	}
	last := make(chan answer, 1)
	closeOut := func() {
		if c, ok := out.(io.Closer); ok {
			c.Close()
		}
	}
	go func() {
		r, err := reply(br)
		last <- answer{r, err}
		if err != nil {
			closeOut()
		}
	}()
	ew := &errWriter{w: out}
	var sent int64
	for _, pt := range m.Parts {
		base := sent
		st, perr := Pack(ew, trees[pt.Name], func(n int64) {
			if progress != nil {
				progress(base + n)
			}
		})
		sent += st.Bytes
		if perr == nil {
			continue
		}
		// The target sees the end and drops what came; its answer
		// says why if the connection broke.
		closeOut()
		a := <-last
		if ew.err == nil {
			return Reply{}, fmt.Errorf("sending the %s: %w", partWords(pt.Name), perr)
		}
		var re *RemoteError
		if errors.As(a.err, &re) {
			return a.r, a.err
		}
		return Reply{}, fmt.Errorf("the connection broke while the %s went (%v); the target keeps nothing of it, fork again", partWords(pt.Name), ew.err)
	}
	a := <-last
	return a.r, a.err
}

// errWriter is w that keeps its first write error.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(b []byte) (int, error) {
	n, err := e.w.Write(b)
	if err != nil && e.err == nil {
		e.err = err
	}
	return n, err
}

// reply reads the target's answer: an error unless it is ok.
func reply(br io.Reader) (Reply, error) {
	var r Reply
	if err := readLine(asBuffered(br), &r); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return r, ErrNoReceiver
		}
		return r, fmt.Errorf("%w (%v)", ErrNoReceiver, err)
	}
	if !r.OK {
		return r, &RemoteError{Msg: r.Error, Fix: r.Fix}
	}
	return r, nil
}
