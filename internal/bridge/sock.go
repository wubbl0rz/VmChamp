package bridge

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// The host socket: a bridge listens on a unix socket in the cache dir
// (Config.Socket, mode 0600, and the peer's uid must be the user's), for
// vmchamp secret on the host. No machine reaches it: the cache dir is not
// mounted into machines. One JSON request per connection, one JSON
// answer:
//
//	{"op":"state"}                                   SockAnswer.State
//	{"op":"answer","id":ID,"name":NAME,"choice":C}   answer an open question
//	{"op":"forget","name":NAME}                      end its grants (secret add, rm)

// SockRequest is a request on the host socket.
type SockRequest struct {
	Op     string `json:"op"`
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	Choice Choice `json:"choice,omitempty"`
}

// SockAnswer is the answer: Error, else State for "state".
type SockAnswer struct {
	Error string       `json:"error,omitempty"`
	State *SecretState `json:"state,omitempty"`
}

// sockWait bounds one connection, either end.
var sockWait = 3 * time.Second

// maxSockRequest is the most bytes of a request.
const maxSockRequest = 4096

// handleSock answers one request.
func (s *server) handleSock(req SockRequest) SockAnswer {
	switch req.Op {
	case "state":
		st := s.secretState()
		return SockAnswer{State: &st}
	case "answer":
		if err := s.secretAnswer(req.ID, req.Name, req.Choice); err != nil {
			return SockAnswer{Error: err.Error()}
		}
		s.log.requestf("secret request %s: %s answered %s on the host (vmchamp secret pending)", req.ID, req.Name, req.Choice)
		return SockAnswer{}
	case "forget":
		s.secretForget(req.Name)
		return SockAnswer{}
	}
	return SockAnswer{Error: fmt.Sprintf("unknown op %q", req.Op)}
}

// serveConn serves one connection: one request, one answer.
func (s *server) serveConn(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(sockWait))
	if err := peerIsUser(c); err != nil {
		s.log.printf("host socket: refused a connection: %v", err)
		return
	}
	line, err := bufio.NewReader(io.LimitReader(c, maxSockRequest)).ReadBytes('\n')
	if err != nil {
		return
	}
	var req SockRequest
	a := SockAnswer{Error: "bad request"}
	if json.Unmarshal(line, &req) == nil {
		a = s.handleSock(req)
	}
	b, _ := json.Marshal(a)
	c.Write(append(b, '\n'))
}

// serveSocket listens on path until stop, which removes it. A file left
// there by a bridge before is replaced: the bridge lock makes this the
// only bridge of the project.
func (s *server) serveSocket(path string) (stop func(), err error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode().Type() != os.ModeSocket {
			return nil, errors.New("there is something else there")
		}
		os.Remove(path)
	}
	l, err := listenSock(path)
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.serveConn(c)
		}
	}()
	return func() {
		l.Close()
		<-done
		os.Remove(path)
	}, nil
}

// SockCall sends req to the bridge listening at path and is its answer.
func SockCall(path string, req SockRequest) (SockAnswer, error) {
	c, err := dialSock(path, sockWait)
	if err != nil {
		return SockAnswer{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(sockWait))
	b, _ := json.Marshal(req)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return SockAnswer{}, err
	}
	line, err := bufio.NewReader(io.LimitReader(c, 4<<20)).ReadBytes('\n')
	if err != nil {
		return SockAnswer{}, err
	}
	var a SockAnswer
	if err := json.Unmarshal(line, &a); err != nil {
		return SockAnswer{}, err
	}
	return a, nil
}
