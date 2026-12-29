package main

// The last events of a login of vmchamp auth, per machine, for its status:
// handed over, renewed, found changed, refused. The log of a bridge has more
// (vmchamp logs --bridge), but one per machine, and none of what a start or
// a command did. No secret: a token is only ever named by its expiry.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// authEvent is one event: What happened to the login in Machine (the login
// machine: authName).
type authEvent struct {
	At      time.Time `json:"at"`
	Machine string    `json:"machine"`
	What    string    `json:"what"`
}

// authEventsMax is the size from which the events move to the one older
// file; authEventsShown is how many a status shows.
const authEventsMax, authEventsShown = 32 << 10, 10

func (n loginNotes) eventsFile() (string, error) { return claudeNoteFile(string(n) + "-events") }

// event notes what happened in machine at now. A failure to note it is no
// one's problem: it is for the status only.
func (n loginNotes) event(machine, what string) {
	path, err := n.eventsFile()
	if err != nil || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	if fi, err := os.Lstat(path); err == nil {
		if !fi.Mode().IsRegular() {
			return
		}
		if fi.Size() > authEventsMax {
			os.Rename(path, path+".old")
		}
	}
	b, _ := json.Marshal(authEvent{At: time.Now().UTC().Truncate(time.Second), Machine: machine, What: fmt.Sprintf("%.200s", what)})
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(b, '\n')) // one write: several bridges append
}

// events are the last max events, the oldest first.
func (n loginNotes) events(max int) (es []authEvent) {
	path, err := n.eventsFile()
	if err != nil {
		return nil
	}
	for _, p := range []string{path + ".old", path} {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4*authEventsMax {
			continue
		}
		b, _ := os.ReadFile(p)
		for l := range strings.Lines(string(b)) {
			var e authEvent
			if json.Unmarshal([]byte(l), &e) == nil && !e.At.IsZero() {
				es = append(es, e)
			}
		}
	}
	return es[len(es)-min(len(es), max):]
}

// eventsTable writes the last events as a block of a status.
func (n loginNotes) eventsTable(w io.Writer) {
	es := n.events(authEventsShown)
	if len(es) == 0 {
		return
	}
	ui.Section(w, "last events")
	var rows [][]string
	for _, e := range es {
		rows = append(rows, []string{whenLong(e.At.Local()), ui.Clean(e.Machine), ui.Clean(e.What)})
	}
	ui.Table(w, []string{"when", "machine", "what"}, rows)
}

// markEvent notes what a new mark of vm says: had is the one before (ok:
// there was one).
func (n loginNotes) markEvent(vm string, had claudeMark, ok bool, t claudeauth.Stamp, own bool) {
	what := ""
	switch {
	case own && (!ok || !had.Own):
		what = "has a login of its own: left alone"
	case own:
	case !ok || had.Own || had.ID != t.ID:
		what = "has the token " + tokenUntil(t)
	case t.ExpiresAt < had.Expires:
		what = "the token was changed in the machine"
	case t.ExpiresAt > had.Expires:
		what = "the token was put back"
	}
	if what != "" {
		n.event(project.NameOf(vm), what)
	}
}

// tokenUntil is "until Mon 28.12. 21:46" of a token.
func tokenUntil(t claudeauth.Stamp) string { return "until " + whenLong(t.Expires().Local()) }
