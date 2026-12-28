package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeQMP serves one QMP connection: greeting, capabilities, then an event before each
// reply from handle. It returns the socket and the commands it got.
func fakeQMP(t *testing.T, handle func(cmd string, args json.RawMessage) (ret any, errClass string, hangup bool)) (string, <-chan string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "q.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	cmds := make(chan string, 16)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		w := json.NewEncoder(c)
		w.Encode(map[string]any{"QMP": map[string]any{"version": map[string]any{}, "capabilities": []string{"oob"}}})
		r := bufio.NewScanner(c)
		caps := false
		for r.Scan() {
			var req struct {
				Execute   string          `json:"execute"`
				Arguments json.RawMessage `json:"arguments"`
				ID        any             `json:"id"`
			}
			json.Unmarshal(r.Bytes(), &req)
			if !caps {
				if req.Execute != "qmp_capabilities" {
					w.Encode(map[string]any{"error": map[string]string{"class": "CommandNotFound", "desc": "caps first"}, "id": req.ID})
					continue
				}
				caps = true
				w.Encode(map[string]any{"return": map[string]any{}, "id": req.ID})
				continue
			}
			cmds <- req.Execute + " " + string(req.Arguments)
			ret, class, hangup := handle(req.Execute, req.Arguments)
			if hangup {
				return
			}
			w.Encode(map[string]any{"event": "SOMETHING", "data": map[string]int{"n": 1}, "timestamp": map[string]int{}})
			w.Encode(map[string]any{"return": map[string]any{}, "id": 999}) // not ours
			if class != "" {
				w.Encode(map[string]any{"error": map[string]string{"class": class, "desc": "no"}, "id": req.ID})
			} else {
				w.Encode(map[string]any{"return": ret, "id": req.ID})
			}
		}
	}()
	return sock, cmds
}

func TestQMP(t *testing.T) {
	sock, cmds := fakeQMP(t, func(cmd string, _ json.RawMessage) (any, string, bool) {
		switch cmd {
		case "query-status":
			return map[string]any{"status": "running", "running": true}, "", false
		case "system_powerdown", "block_resize":
			return map[string]any{}, "", false
		case "quit":
			return nil, "", true
		}
		return nil, "CommandNotFound", false
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	q, err := dialQMP(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	q.Events = make(chan QMPEvent, 8)
	st, err := q.QueryStatus(ctx)
	if err != nil || st != "running" {
		t.Fatalf("status %q %v", st, err)
	}
	if got := <-cmds; got != "query-status " {
		t.Fatalf("sent %q", got)
	}
	if e := <-q.Events; e.Event != "SOMETHING" {
		t.Fatalf("event %+v", e)
	}
	if err := q.SystemPowerdown(ctx); err != nil {
		t.Fatal(err)
	}
	<-cmds
	if err := q.BlockResize(ctx, "disk0", 1<<30); err != nil {
		t.Fatal(err)
	}
	if got := <-cmds; got != `block_resize {"device":"disk0","size":1073741824}` {
		t.Fatalf("sent %q", got)
	}
	var qe *QMPError
	if err := q.Execute(ctx, "nope", nil, nil); !errors.As(err, &qe) || qe.Class != "CommandNotFound" {
		t.Fatalf("err %v", err)
	}
	<-cmds
	if err := q.Quit(ctx); err != nil {
		t.Fatalf("quit: %v", err)
	}
}

func TestQMPContext(t *testing.T) {
	t.Parallel()
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	sock, _ := fakeQMP(t, func(string, json.RawMessage) (any, string, bool) {
		<-done
		return nil, "", false
	})
	q, err := dialQMP(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := q.QueryStatus(ctx); err == nil {
		t.Fatal("no timeout")
	}
}

func TestQMPNoServer(t *testing.T) {
	if _, err := dialQMP(context.Background(), filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("dialled nothing")
	}
}

// The guest goes on by QEMU's own doing: never the commands stop and cont,
// which leave it paused if vmchamp ends between them.
func TestQMPPauseOnce(t *testing.T) {
	sock, cmds := fakeQMP(t, func(string, json.RawMessage) (any, string, bool) { return map[string]any{}, "", false })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	q, err := dialQMP(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if err := q.PauseOnce(ctx, null); err != nil {
		t.Fatal(err)
	}
	if got := <-cmds; got != `getfd {"fdname":"vmchamp-null"}` {
		t.Errorf("sent %q", got)
	}
	var a struct {
		Protocol string
		Length   int
	}
	name, args, _ := strings.Cut(<-cmds, " ")
	if json.Unmarshal([]byte(args), &a); name != "dump-guest-memory" || a.Protocol != "fd:vmchamp-null" || a.Length != 4096 {
		t.Errorf("sent %s %s", name, args)
	}
	if len(cmds) != 0 {
		t.Errorf("more commands: %s", <-cmds)
	}
}
