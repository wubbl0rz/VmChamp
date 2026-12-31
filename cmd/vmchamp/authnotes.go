package main

// What the host notes of a login of vmchamp auth (claude's, codex's),
// without a secret: per machine what it has (claudeMark), a login that was
// found ended (claudeEnd), both in claudeDir, kept over a reboot as the
// machines are; and a renewal that fails (claudeFail), in authDir, gone
// with a reboot.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// loginNotes are the notes of one tool's login: its name is the prefix of
// their files.
type loginNotes string

const claudeNotes, codexNotes loginNotes = "claude", "codex"

// marksDir holds a claudeMark per machine, by its machine name.
func (n loginNotes) marksDir() (string, error) { return claudeNoteFile(string(n) + "-machines") }

func (n loginNotes) markFile(vm string) (string, error) {
	if vm == "" || vm != filepath.Base(vm) || vm == "/" || strings.HasPrefix(vm, ".") {
		return "", fmt.Errorf("no machine name: %q", vm)
	}
	dir, err := n.marksDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, vm), nil
}

// markSave notes that vm got t (own: has a login of its own). Nothing for
// vm "" (tests).
func (n loginNotes) markSave(vm string, t claudeauth.Stamp, own bool) error {
	if vm == "" {
		return nil
	}
	path, err := n.markFile(vm)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	had, ok := n.markLoad(vm)
	m := claudeMark{Got: time.Now().UTC().Truncate(time.Second), Own: own}
	if !own {
		m.ID, m.Expires = t.ID, t.ExpiresAt
	}
	b, _ := json.Marshal(m)
	if err := fsutil.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		return err
	}
	n.markEvent(vm, had, ok, t, own)
	return nil
}

// markRemove notes that vm has none of ours.
func (n loginNotes) markRemove(vm string) error {
	if vm == "" {
		return nil
	}
	path, err := n.markFile(vm)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if err == nil {
		n.event(project.NameOf(vm), "has no login of vmchamp auth any more")
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// markLoad is vm's claudeMark; ok is false without one.
func (n loginNotes) markLoad(vm string) (m claudeMark, ok bool) {
	path, err := n.markFile(vm)
	if err != nil {
		return m, false
	}
	if !readNote(path, &m) {
		return claudeMark{}, false
	}
	return m, true
}

// readNote reads the small JSON note at path into v.
func readNote(path string, v any) bool {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4<<10 {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

func (n loginNotes) endFile() (string, error) { return claudeNoteFile(string(n) + "-ended") }

// endLoad is the noted end; ok is false without one.
func (n loginNotes) endLoad() (e claudeEnd, ok bool) {
	path, err := n.endFile()
	if err != nil {
		return e, false
	}
	if !readNote(path, &e) || e.Found.IsZero() || e.ID == "" {
		return claudeEnd{}, false
	}
	return e, true
}

// endNote notes at now that the login with the token id has ended; one
// noted already keeps its time.
func (n loginNotes) endNote(id string, now time.Time) error {
	if e, ok := n.endLoad(); ok && e.ID == id {
		return nil
	}
	path, err := n.endFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(claudeEnd{Found: now.UTC().Truncate(time.Second), ID: id})
	n.event(authName, "the sign-in was found ended")
	return fsutil.WriteFile(path, append(b, '\n'), 0o600)
}

// endClear: the login is active, or another, or gone by a logout.
func (n loginNotes) endClear() error {
	path, err := n.endFile()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (n loginNotes) failFile() (string, error) { return authFile(string(n) + "-renew-failed") }

// noteMem holds, for this process, the failure and the try of a renewal
// whose note could not be written (the runtime dir full or read-only): the
// pacing of the tries holds without the files, so a bridge does not start
// the login machine at every round.
var noteMem = struct {
	sync.Mutex
	fail  map[loginNotes]claudeFail
	tried map[loginNotes]time.Time
}{fail: map[loginNotes]claudeFail{}, tried: map[loginNotes]time.Time{}}

// failLoad is the noted failure; ok is false without one.
func (n loginNotes) failLoad() (f claudeFail, ok bool) {
	if path, err := n.failFile(); err == nil && readNote(path, &f) && !f.Last.IsZero() {
		ok = true
	} else {
		f = claudeFail{}
	}
	noteMem.Lock()
	defer noteMem.Unlock()
	if m, held := noteMem.fail[n]; held && (!ok || m.Last.After(f.Last)) {
		return m, true
	}
	return f, ok
}

// failNote notes that a renewal failed with err at now. A failure noted
// long ago (no try since twice the slow pace) is another story: this one
// starts anew.
func (n loginNotes) failNote(err error, now time.Time) {
	f, ok := n.failLoad()
	if !ok || now.Sub(f.Last) > 2*n.slowGap() {
		f.Since = now.UTC()
	}
	f.Last = now.UTC()
	what := fmt.Sprintf("%.300s", err.Error())
	if !ok || f.What != what {
		n.event(authName, "renewing failed: "+what) // once, not at every try
	}
	f.What = what
	b, _ := json.Marshal(f)
	path, werr := n.failFile()
	if werr == nil {
		werr = fsutil.WriteFile(path, append(b, '\n'), 0o600)
	}
	noteMem.Lock()
	defer noteMem.Unlock()
	if werr != nil {
		noteMem.fail[n] = f
	} else {
		delete(noteMem.fail, n)
	}
}

func (n loginNotes) triedFile() (string, error) { return authFile(string(n) + "-renew-tried") }

// triedNote notes at now a start of the login machine for a renewal,
// however it ends; tried is when the last one was.
func (n loginNotes) triedNote(now time.Time) {
	path, err := n.triedFile()
	if err == nil {
		err = fsutil.WriteFile(path, []byte(now.UTC().Format(time.RFC3339Nano)+"\n"), 0o600)
	}
	noteMem.Lock()
	defer noteMem.Unlock()
	if err != nil {
		noteMem.tried[n] = now
	} else {
		delete(noteMem.tried, n)
	}
}

func (n loginNotes) tried() (time.Time, bool) {
	t, ok := n.triedRead()
	noteMem.Lock()
	defer noteMem.Unlock()
	if m, held := noteMem.tried[n]; held && (!ok || m.After(t)) {
		return m, true
	}
	return t, ok
}

// triedRead is tried as its file says.
func (n loginNotes) triedRead() (time.Time, bool) {
	path, err := n.triedFile()
	if err != nil {
		return time.Time{}, false
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 64 {
		return time.Time{}, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b)))
	return t, err == nil
}

// slowGap is the slowest pace of the tries of n's renewal.
func (n loginNotes) slowGap() time.Duration {
	if n == codexNotes {
		return codexFailSlowGap
	}
	return claudeRenewSlowGap
}

// failClear: the renewal works again.
func (n loginNotes) failClear() {
	noteMem.Lock()
	delete(noteMem.fail, n)
	noteMem.Unlock()
	if path, err := n.failFile(); err == nil {
		os.Remove(path)
	}
}
