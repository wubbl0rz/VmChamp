package engine

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// frame is payload as the engine sends a container's output without a
// terminal: a header (its stream: 1 stdout, 2 stderr; its length) first.
func frame(stream byte, payload string) []byte {
	h := []byte{stream, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(h[4:], uint32(len(payload)))
	return append(h, payload...)
}

// Output asks the engine for the container's logs, stdout and stderr in
// the order they came, with the tail, since and timestamps asked; a
// container with a tty (dockerConfig's) has one raw stream; a container
// not there is ErrNoOutput; a vm machine has none.
func TestOutput(t *testing.T) {
	var query string
	tty := false
	useDocker(t, engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		if engineMeta(w, r, dockerVersion, `{"ID":"ENG1","Name":"h"}`) {
			return
		}
		if strings.HasSuffix(r.URL.Path, "/containers/vmchamp-a/json") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"Id":"a","Name":"/vmchamp-a","Config":{"Tty":%t}}`, tty)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/containers/vmchamp-a/logs") {
			noSuchContainer(w)
			return
		}
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
		if tty {
			w.Write([]byte("[  OK  ] Reached target multi-user.target\r\n"))
			return
		}
		w.Write(frame(1, "Welcome to Debian\n"))
		w.Write(frame(2, "oops\n"))
		w.Write(frame(1, "login:\n"))
	}))
	ctx := context.Background()
	var b strings.Builder
	since := time.Unix(1700000000, 5)
	m := &Machine{Name: "vmchamp-a", Backend: BackendContainer}
	if err := Output(ctx, m, &b, OutputOptions{Tail: 21, Since: since, Timestamps: true}); err != nil {
		t.Fatal(err)
	}
	if b.String() != "Welcome to Debian\noops\nlogin:\n" {
		t.Errorf("output %q", b.String())
	}
	for _, want := range []string{"tail=21", "since=1700000000", "timestamps=1", "stdout=1", "stderr=1"} {
		if !strings.Contains(query, want) {
			t.Errorf("query %q lacks %s", query, want)
		}
	}
	if err := Output(ctx, m, &b, OutputOptions{}); err != nil || !strings.Contains(query, "tail=all") {
		t.Errorf("all: %v, query %q", err, query)
	}
	tty = true
	b.Reset()
	if err := Output(ctx, m, &b, OutputOptions{}); err != nil || b.String() != "[  OK  ] Reached target multi-user.target\r\n" {
		t.Errorf("with a tty: %q, %v", b.String(), err)
	}
	if err := Output(ctx, &Machine{Name: "vmchamp-gone", Backend: BackendContainer}, &b, OutputOptions{}); !errors.Is(err, ErrNoOutput) {
		t.Errorf("gone: %v", err)
	}
	if err := Output(ctx, &Machine{Name: "vmchamp-a", Backend: BackendVM}, &b, OutputOptions{}); err == nil {
		t.Error("a vm's output: no error")
	}
	if !CapsOf(BackendContainer).Output || CapsOf(BackendVM).Output {
		t.Error("Caps.Output: the container's only")
	}
}
