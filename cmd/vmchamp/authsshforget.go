package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/sshagent"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// sshWarning is what sshForget could not do: it stops nothing.
type sshWarning struct{ text, fix string }

// sshForget forgets those keys of names that no machine of this setup
// has (any more): the record of each goes, so auth ssh load loads it no
// more, and the key leaves the vmchamp ssh agent. It is the names it
// forgot. A key with a machine or without a record stays as it is. An
// agent that does not answer or a record that does not go is a warning.
func sshForget(names []string) (forgotten []string, warns []sshWarning) {
	names = slices.Compact(slices.Sorted(slices.Values(names)))
	for _, name := range names {
		if settings.CheckSSHKeyName(name) != nil {
			continue
		}
		fix := "vmchamp auth ssh rm " + name
		used, err := sshKeyUsers(name)
		if err == nil && len(used) > 0 {
			continue
		}
		var recs sshagent.Records
		if err == nil {
			recs, err = sshRecords()
		}
		if err != nil {
			warns = append(warns, sshWarning{fmt.Sprintf("ssh key %s is not forgotten: %v", name, err), fix})
			continue
		}
		rec, err := recs.Get(name)
		if errors.Is(err, sshagent.ErrNoRecord) {
			continue
		}
		// A record that does not read names no key to unload.
		if err == nil {
			up, uerr := sshUpstream()
			if uerr == nil {
				uerr = up.Unload(rec.Fingerprint)
			}
			if uerr != nil {
				warns = append(warns, sshWarning{fmt.Sprintf("ssh key %s may still be in the vmchamp ssh agent: %v", name, uerr), "vmchamp auth ssh unload"})
			}
		}
		if err := recs.Drop(name); err != nil {
			warns = append(warns, sshWarning{fmt.Sprintf("ssh key %s is not forgotten: %v", name, err), fix})
			continue
		}
		forgotten = append(forgotten, name)
	}
	return forgotten, warns
}

// sshForgotten names forgotten keys in a result line: "ssh key github",
// "2 ssh keys"; "" for none.
func sshForgotten(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return "ssh key " + names[0]
	}
	return counted(len(names), "ssh key")
}

// printSSHWarnings prints warns, each with its fix.
func printSSHWarnings(w io.Writer, warns []sshWarning) {
	for _, n := range warns {
		ui.Problem(w, ui.KindWarning, n.text, n.fix)
	}
}

// sshKeysOf are the names of the ssh keys s has (nil: none).
func sshKeysOf(s *settings.Settings) []string {
	if s == nil {
		return nil
	}
	var names []string
	for _, k := range s.Keys() {
		names = append(names, k.Name)
	}
	return names
}

// sshKeysIn are the names of the ssh keys that the settings files among
// paths have: read before the files go.
func sshKeysIn(paths []string) []string {
	var names []string
	for _, path := range paths {
		if !strings.HasSuffix(path, project.SettingsExt) {
			continue
		}
		if s, err := settings.Load(path); err == nil {
			names = append(names, sshKeysOf(s)...)
		}
	}
	return names
}
