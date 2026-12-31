package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// wireControl tells whether s has a control character a terminal acts on.
func wireControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < ' ' && r != '\t' && r != '\n' || r >= 0x7f && r < 0xa0 })
}

// FuzzNetdKeeper: whatever a caged netd that was taken over writes on the
// wire, the keeper ends with it, writes its own record and nothing beside
// it, and logs nothing a terminal acts on.
func FuzzNetdKeeper(f *testing.F) {
	msg := func(t byte, s string) string { return string([]byte{t, 0, 0, 0, byte(len(s))}) + s }
	f.Add([]byte(msg(netdMsgReady, "") + msg(netdMsgReady, "") + msg(netdMsgDeny, "no \x1b[2J\nx") + msg(netdMsgSync, "")))
	f.Add([]byte(msg(netdMsgRecord, "{}") + msg(netdMsgClear, "") + msg(netdMsgClear, "")))
	f.Add([]byte{netdMsgRecord, 0xff, 0xff, 0xff, 0xff})
	f.Add([]byte{netdMsgDeny, 0, 0, 0, 9, 'x'})
	f.Fuzz(func(t *testing.T, b []byte) {
		dir := t.TempDir()
		var deny, log bytes.Buffer
		k := &netdKeeper{log: func(s string) { log.WriteString(s + "\n") }, deny: &deny, record: filepath.Join(dir, "record"), ready: make(chan struct{})}
		k.serve(io.NopCloser(bytes.NewReader(b)), io.Discard)
		if wireControl(deny.String()) || wireControl(log.String()) {
			t.Fatalf("deny %q, log %q", deny.String(), log.String())
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range ents {
			if e.Name() != "record" {
				t.Fatalf("wrote %s", e.Name())
			}
		}
	})
}

// FuzzAuthEvents: whatever the events file of a login holds, a status shows
// at most its number of events and nothing a terminal acts on.
func FuzzAuthEvents(f *testing.F) {
	f.Add([]byte(`{"at":"2026-12-28T20:00:00Z","machine":"api","what":"renewed"}` + "\n"))
	f.Add([]byte(`{"at":"2026-12-28T20:00:00Z","machine":"\u001b[2J","what":"\u009b2J\u202e"}` + "\n{\n"))
	f.Add([]byte(`{"at":"9999-12-31T23:59:59Z"}` + "\nnull\n[]\n"))
	f.Setenv("VMCHAMP_DIR", f.TempDir())
	path, err := loginNotes("fuzz").eventsFile()
	if err != nil {
		f.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		es := loginNotes("fuzz").events(authEventsShown)
		if len(es) > authEventsShown {
			t.Fatalf("%d events", len(es))
		}
		for _, e := range es {
			if e.At.IsZero() || e.At.Equal(time.Time{}) {
				t.Fatalf("%+v", e)
			}
		}
		var out bytes.Buffer
		loginNotes("fuzz").eventsTable(&out)
		if s := out.String(); wireControl(strings.ReplaceAll(s, "\x1b[", "")) || strings.Contains(s, "\u202e") {
			t.Fatalf("%q", s)
		}
	})
}

// FuzzForkName: a name fork --name takes makes one path element and no
// machine of vmchamp's own.
func FuzzForkName(f *testing.F) {
	for _, s := range []string{"web", "web-2", "..", "-rf", "a/b", "auth", "Web", "a\n", strings.Repeat("a", 33), project.LoginName, project.BuilderName} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if forkBadName(s) != "" {
			return
		}
		if s == "" || len(s) > 32 || filepath.Base(s) != s || s[0] == '.' || s[0] == '-' || s == project.LoginName || s == project.BuilderName ||
			strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			t.Fatalf("%q is taken", s)
		}
	})
}
