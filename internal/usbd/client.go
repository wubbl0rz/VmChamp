package usbd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"syscall"
	"time"
)

// Client is vmchamp's connection to the daemon. Its devices stay in the
// machine while it is open: Close gives them back.
type Client struct {
	mu sync.Mutex
	c  *net.UnixConn
	r  *bufio.Reader
}

// ErrNotInstalled: no daemon answers at the socket.
var ErrNotInstalled = errors.New("the USB helper is not installed")

// Dial connects to the daemon at path (Socket).
func Dial(ctx context.Context, path string) (*Client, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return nil, ErrNotInstalled
		}
		return nil, fmt.Errorf("the USB helper: %w", err)
	}
	return &Client{c: c.(*net.UnixConn), r: bufio.NewReaderSize(c, maxLine)}, nil
}

// Close ends the session: the daemon gives its devices back to macOS.
func (c *Client) Close() error { return c.c.Close() }

// clientWait bounds one exchange.
const clientWait = 20 * time.Second

func (c *Client) do(req Request, fd int) (Reply, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.c.SetDeadline(time.Now().Add(clientWait))
	defer c.c.SetDeadline(time.Time{})
	b, _ := json.Marshal(req)
	b = append(b, '\n')
	var oob []byte
	if fd >= 0 {
		oob = syscall.UnixRights(fd)
	}
	if _, _, err := c.c.WriteMsgUnix(b, oob, nil); err != nil {
		return Reply{}, fmt.Errorf("the USB helper: %w", err)
	}
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		return Reply{}, fmt.Errorf("the USB helper: no answer: %w", err)
	}
	var rep Reply
	if err := json.Unmarshal(line, &rep); err != nil {
		return Reply{}, fmt.Errorf("the USB helper: %w", err)
	}
	if rep.Err != "" {
		return rep, errors.New(rep.Err)
	}
	return rep, nil
}

// Hello is the daemon's version.
func (c *Client) Hello() (string, error) {
	rep, err := c.do(Request{Op: OpHello}, -1)
	return rep.Version, err
}

// Claim has the daemon capture these devices as soon as they show up.
func (c *Client) Claim(specs []string) error {
	_, err := c.do(Request{Op: OpClaim, Specs: specs}, -1)
	return err
}

// Attach has the daemon capture the device spec at location and serve it
// on conn (the vsock connection into the machine; the daemon gets a copy,
// the caller closes its own).
func (c *Client) Attach(location uint32, spec string, conn syscall.Conn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var rep Reply
	var derr error
	if err := raw.Control(func(fd uintptr) {
		rep, derr = c.do(Request{Op: OpAttach, Location: location, Spec: spec}, int(fd))
	}); err != nil {
		return 0, err
	}
	return rep.ID, derr
}

// Detach gives the attachment id back to macOS.
func (c *Client) Detach(id int) error {
	_, err := c.do(Request{Op: OpDetach, ID: id}, -1)
	return err
}

// List is what the session has attached.
func (c *Client) List() ([]Attached, error) {
	rep, err := c.do(Request{Op: OpList}, -1)
	return rep.Attached, err
}
