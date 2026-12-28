package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// qmpClient is a QMP connection to one qemu. Not safe for concurrent use.
type qmpClient struct {
	conn net.Conn
	r    *bufio.Reader
	id   int
	// Events gets the asynchronous events if set; a full channel drops them.
	Events chan QMPEvent
}

// QMPEvent is an asynchronous QMP event.
type QMPEvent struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

// QMPError is an error reply.
type QMPError struct {
	Class, Desc string
}

func (e *QMPError) Error() string { return "qmp: " + e.Class + ": " + e.Desc }

type qmpMsg struct {
	QMP    json.RawMessage `json:"QMP"`
	Event  string          `json:"event"`
	Data   json.RawMessage `json:"data"`
	ID     *int            `json:"id"`
	Return json.RawMessage `json:"return"`
	Error  *struct {
		Class string `json:"class"`
		Desc  string `json:"desc"`
	} `json:"error"`
}

// dialQMP connects to the QMP socket at path, reads the greeting and
// leaves the capabilities negotiation.
func dialQMP(ctx context.Context, path string) (*qmpClient, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	q := &qmpClient{conn: conn, r: bufio.NewReader(conn)}
	stop := q.watch(ctx)
	defer stop()
	m, err := q.read()
	if err == nil && m.QMP == nil {
		err = errors.New("qmp: no greeting")
	}
	if err == nil {
		err = q.call("qmp_capabilities", nil, nil)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return q, nil
}

// Close closes the connection.
func (q *qmpClient) Close() error { return q.conn.Close() }

// watch makes ctx's deadline and cancel apply to the connection.
func (q *qmpClient) watch(ctx context.Context) func() {
	dl, _ := ctx.Deadline()
	q.conn.SetDeadline(dl)
	stop := context.AfterFunc(ctx, func() { q.conn.SetDeadline(time.Unix(1, 0)) })
	return func() { stop() }
}

func (q *qmpClient) read() (*qmpMsg, error) {
	line, err := q.r.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var m qmpMsg
	if err := json.Unmarshal(line, &m); err != nil {
		return nil, fmt.Errorf("qmp: %w", err)
	}
	return &m, nil
}

// Execute runs cmd with args (nil for none) and decodes the return into
// out (nil to drop it).
func (q *qmpClient) Execute(ctx context.Context, cmd string, args, out any) error {
	stop := q.watch(ctx)
	defer stop()
	return q.call(cmd, args, out)
}

// ExecuteFD is Execute with f sent along (SCM_RIGHTS), as add-fd takes
// it.
func (q *qmpClient) ExecuteFD(ctx context.Context, cmd string, args, out any, f *os.File) error {
	stop := q.watch(ctx)
	defer stop()
	return q.callFD(cmd, args, out, f)
}

func (q *qmpClient) call(cmd string, args, out any) error { return q.callFD(cmd, args, out, nil) }

func (q *qmpClient) callFD(cmd string, args, out any, f *os.File) error {
	q.id++
	id := q.id
	req := map[string]any{"execute": cmd, "id": id}
	if args != nil {
		req["arguments"] = args
	}
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if f != nil {
		uc, ok := q.conn.(*net.UnixConn)
		if !ok {
			return errors.New("qmp: an fd needs a unix socket")
		}
		n, oobn, err := uc.WriteMsgUnix(b, unix.UnixRights(int(f.Fd())), nil)
		if err == nil && (n != len(b) || oobn == 0) {
			err = errors.New("qmp: short write")
		}
		if err != nil {
			return err
		}
	} else if _, err := q.conn.Write(b); err != nil {
		return err
	}
	for {
		m, err := q.read()
		if err != nil {
			return err
		}
		if m.Event != "" {
			if q.Events != nil {
				select {
				case q.Events <- QMPEvent{m.Event, m.Data}:
				default:
				}
			}
			continue
		}
		if m.ID == nil || *m.ID != id {
			continue
		}
		if m.Error != nil {
			return &QMPError{m.Error.Class, m.Error.Desc}
		}
		if out != nil && m.Return != nil {
			return json.Unmarshal(m.Return, out)
		}
		return nil
	}
}

// QueryStatus is the run state ("running", "paused", "shutdown", ...).
func (q *qmpClient) QueryStatus(ctx context.Context) (string, error) {
	var r struct {
		Status string `json:"status"`
	}
	err := q.Execute(ctx, "query-status", nil, &r)
	return r.Status, err
}

// SystemPowerdown presses the ACPI power button.
func (q *qmpClient) SystemPowerdown(ctx context.Context) error {
	return q.Execute(ctx, "system_powerdown", nil, nil)
}

// Cont continues a guest that is paused, also one QEMU paused after a
// failed disk write (io-error): the write is tried again.
func (q *qmpClient) Cont(ctx context.Context) error {
	return q.Execute(ctx, "cont", nil, nil)
}

// PauseOnce stops the guest for a moment; QEMU lets it go on by itself. The
// dump that does it goes to null, /dev/null.
func (q *qmpClient) PauseOnce(ctx context.Context, null *os.File) error {
	const fd = "vmchamp-null"
	if err := q.ExecuteFD(ctx, "getfd", map[string]any{"fdname": fd}, nil, null); err != nil {
		return err
	}
	return q.Execute(ctx, "dump-guest-memory", map[string]any{"paging": false, "protocol": "fd:" + fd, "begin": guestRAM(runtime.GOARCH), "length": 4096}, nil)
}

// guestRAM is where the guest's memory starts: q35's, arm64's virt.
func guestRAM(arch string) int64 {
	if arch == "arm64" {
		return 1 << 30
	}
	return 0
}

// SystemWakeup wakes a guest that sleeps (suspended).
func (q *qmpClient) SystemWakeup(ctx context.Context) error {
	return q.Execute(ctx, "system_wakeup", nil, nil)
}

// Quit ends qemu at once. qemu closing the socket first is success.
func (q *qmpClient) Quit(ctx context.Context) error {
	err := q.Execute(ctx, "quit", nil, nil)
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// BlockResize grows the drive with id device (disk<i>) to size bytes.
func (q *qmpClient) BlockResize(ctx context.Context, device string, size int64) error {
	return q.Execute(ctx, "block_resize", map[string]any{"device": device, "size": size}, nil)
}
