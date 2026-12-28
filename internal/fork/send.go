package fork

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

// ErrNoReceiver: the target answered nothing, or not as a vmchamp that
// knows fork (none there, an older one, a shell that printed
// something).
var ErrNoReceiver = errors.New("no answer from vmchamp on the target")

// Send is the source's end: it sends m to the target (out: what the
// target reads; in: what it answers; target: its name as the user gave
// it, for the messages), and after the target's ok (onPlan sees its
// notes first) each of m.Parts from its dir in trees (part name → dir),
// and returns the target's last reply. A refusal is a *RemoteError.
// progress, if not nil, gets the bytes of all parts sent so far.
func Send(in io.Reader, out io.Writer, m *Manifest, target string, trees map[string]string, onPlan func(Reply), progress func(int64)) (Reply, error) {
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
	r, err := firstReply(br, target)
	if err != nil {
		return r, err
	}
	if onPlan != nil {
		onPlan(r)
	}
	if len(m.Parts) == 0 {
		return reply(br, target)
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
		r, err := reply(br, target)
		last <- answer{r, err}
		if err != nil {
			closeOut()
		}
	}()
	ew := &errWriter{w: out}
	var sent int64
	for _, pt := range m.Parts {
		base := sent
		st, perr := pack(ew, trees[pt.Name], leftOutOf(pt.Name, trees[pt.Name]), func(n int64) {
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
		// Not ew.err itself (a pipe's "file already closed"): no
		// news to the user. A receiver that ended on its own removed
		// what came; one killed hard could not.
		return Reply{}, &BrokeError{Part: pt.Name, Target: target, Err: ew.err}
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

// BrokeError: the connection broke while Part went, with no answer
// from Target; Err is the write's error (for a log, not the user).
type BrokeError struct {
	Part, Target string
	Err          error
}

func (e *BrokeError) Error() string {
	return fmt.Sprintf("the connection broke while the %s was sent; nothing changed on %s: fork again",
		partWords(e.Part), e.Target)
}

func (e *BrokeError) Unwrap() error { return e.Err }

// maxNoise bounds what firstReply skips before the target's first answer.
const maxNoise = 64 << 10

// firstReply is reply for the target's first answer, after the lines a
// shell's startup files on the target may print to stdout (a greeting in
// ~/.bashrc, which bash reads for ssh's commands too): skipped, up to
// maxNoise bytes. Once vmchamp runs there, only its answers come.
func firstReply(br *bufio.Reader, target string) (Reply, error) {
	skipped := 0
	for {
		b, err := br.Peek(1)
		if err != nil || b[0] == '{' {
			break
		}
		line, err := br.ReadSlice('\n')
		skipped += len(line)
		if errors.Is(err, bufio.ErrBufferFull) {
			err = nil
		}
		if err != nil || skipped > maxNoise {
			return Reply{}, ErrNoReceiver
		}
	}
	return reply(br, target)
}

// reply reads the target's answer, its messages naming target: an
// error unless it is ok.
func reply(br io.Reader, target string) (Reply, error) {
	var r Reply
	if err := readLine(asBuffered(br), &r); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return r, ErrNoReceiver
		}
		return r, fmt.Errorf("%w (%v)", ErrNoReceiver, err)
	}
	r = r.named(target)
	if !r.OK {
		return r, &RemoteError{Msg: r.Error, Fix: r.Fix}
	}
	return r, nil
}
