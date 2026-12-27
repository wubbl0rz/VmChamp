package main

// The wire between netd's two processes. The caged netd writes messages to
// its fd 3: a type, the length (4 bytes, big-endian), the payload. The
// keeper answers netdMsgSync with that byte on the caged netd's stdin,
// whose end tells it to end.

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"sync"
)

const (
	netdMsgReady  = 'r' // it serves
	netdMsgDeny   = 'd' // a line for the log of refusals
	netdMsgSync   = 's' // bring its copies of the rules up to date (netdCopies)
	netdMsgRecord = 'b' // the record of blocks' file, whole
	netdMsgClear  = 'c' // no record any more
)

// netdMsgMax caps a message by its type; one not here is refused.
var netdMsgMax = map[byte]uint32{
	netdMsgReady: 0, netdMsgDeny: 64 << 10, netdMsgSync: 0, netdMsgRecord: 16 << 20, netdMsgClear: 0,
}

func readNetdMsg(r io.Reader) (t byte, b []byte, err error) {
	var h [5]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(h[1:])
	if max, ok := netdMsgMax[h[0]]; !ok || n > max {
		return 0, nil, fmt.Errorf("a message of type %q and %d bytes", h[0], n)
	}
	b = make([]byte, n)
	_, err = io.ReadFull(r, b)
	return h[0], b, err
}

// netdWire is the caged netd's side.
type netdWire struct {
	w  io.Writer
	mu sync.Mutex

	syncMu sync.Mutex
	synced chan struct{}
}

func (n *netdWire) send(t byte, b []byte) error {
	if uint32(len(b)) > netdMsgMax[t] {
		if t != netdMsgDeny {
			return fmt.Errorf("%d bytes are too many", len(b))
		}
		b = b[:netdMsgMax[t]]
	}
	m := append(binary.BigEndian.AppendUint32([]byte{t}, uint32(len(b))), b...)
	n.mu.Lock()
	defer n.mu.Unlock()
	_, err := n.w.Write(m)
	return err
}

// answers reads the keeper's answers from r until its end, then calls end.
func (n *netdWire) answers(r io.Reader, end func()) {
	b := make([]byte, 1)
	for {
		if _, err := r.Read(b); err != nil {
			end()
			return
		}
		select {
		case n.synced <- struct{}{}:
		default:
		}
	}
}

// sync has the keeper bring the copies up to date and waits until they
// are (done: no longer, this netd ends).
func (n *netdWire) sync(done <-chan struct{}) {
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	if n.send(netdMsgSync, nil) != nil {
		return
	}
	select {
	case <-n.synced:
	case <-done:
	}
}

// newNetdWire is the wire on the inherited fd.
func newNetdWire() *netdWire {
	return &netdWire{w: os.NewFile(netdWireFD, "keeper"), synced: make(chan struct{}, 1)}
}
