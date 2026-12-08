package main

// vmchamp self config: vmchamp's own settings (package config, the TOML
// file project.ConfigFile), listed, read, set (KEY=VALUE…), unset and
// edited: one key's line changes, the rest of the file stays.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// configFlags is vmchamp self config's flag set; unset: --unset.
func configFlags() (fl *flag.FlagSet, unset *string) {
	fl = newFlags("self config")
	unset = fl.String("unset", "", "reset KEY to its default")
	return fl, unset
}

// runConfig is vmchamp self config [KEY=VALUE… | KEY | --unset KEY | edit].
func runConfig(ctx context.Context, args []string) error {
	fl, unset := configFlags()
	pos := parseInterspersed(fl, args)
	unsetGiven := false
	fl.Visit(func(f *flag.Flag) { unsetGiven = unsetGiven || f.Name == "unset" })
	path, err := project.ConfigFile()
	if err != nil {
		return err
	}
	w := os.Stdout
	switch {
	case unsetGiven:
		if len(pos) > 0 {
			commandError(fl.Name(), "--unset takes the key alone: vmchamp self config --unset KEY")
		}
		return configUnset(w, path, configKey(fl, *unset))
	case len(pos) == 0:
		return configList(w, path)
	case pos[0] == "edit":
		if len(pos) > 1 {
			commandError(fl.Name(), "unexpected arguments %q", pos[1:])
		}
		return configEdit(ctx, w, path)
	case len(pos) == 1 && !strings.Contains(pos[0], "="):
		return configGet(w, path, configKey(fl, pos[0]))
	}
	var sets []configPair
	for _, a := range pos {
		k, v, ok := strings.Cut(a, "=")
		if !ok {
			commandError(fl.Name(), "%q is no KEY=VALUE: vmchamp self config KEY=VALUE… sets keys, KEY alone shows one", a)
		}
		key := configKey(fl, k)
		if slices.ContainsFunc(sets, func(p configPair) bool { return p.key == key }) {
			commandError(fl.Name(), "%s is given twice", k)
		}
		sets = append(sets, configPair{key, v})
	}
	return configSet(w, path, sets)
}

// configPair is a KEY=VALUE of vmchamp self config.
type configPair struct {
	key   *config.Key
	value string
}

// configKey is the key name; an unknown one is a usage error.
func configKey(fl *flag.FlagSet, name string) *config.Key {
	k, err := config.Lookup(name)
	if err != nil {
		commandError(fl.Name(), "%v", err)
	}
	return k
}

// readConfig is the file at path (nil if there is none) and what it
// says; an error if it does not read, pointing at config edit.
func readConfig(path string) ([]byte, *config.Config, error) {
	b, err := config.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	c, err := config.Parse(b)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %v. %s fixes it", path, err, ui.Cyan("vmchamp self config edit"))
	}
	return b, c, nil
}

// configList prints a head line with the file, then every key: its
// value, where that comes from (the file or the default) and what the
// key is.
func configList(w io.Writer, path string) error {
	b, c, err := readConfig(path)
	if err != nil {
		return err
	}
	var l ui.KVList
	for i := range config.Keys {
		k := &config.Keys[i]
		origin := "default"
		if config.Origin(b, k.Name) > 0 {
			origin = "from the file"
		}
		l.Add(k.Name, "%s%s", k.Get(c), ui.Aside(origin+" · "+k.Description))
	}
	where := path
	if b == nil {
		where += " (none yet)"
	}
	fmt.Fprintf(w, "%s%s\n\n", ui.Bold("config"), ui.Aside(where))
	l.Write(w)
	return nil
}

// configGet prints the value of k: the file's, else the default.
func configGet(w io.Writer, path string, k *config.Key) error {
	_, c, err := readConfig(path)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, k.Get(c))
	return err
}

// configSet sets each key of sets to its value in the file at path
// (made if missing): its line gets the value, else a line is added at
// the end; the rest of the file stays. A value its key refuses, or a
// file that would not read after it, is refused with the reason, and
// none is set.
func configSet(w io.Writer, path string, sets []configPair) error {
	for _, p := range sets {
		if strings.ContainsAny(p.value, "\n\r") {
			return fmt.Errorf("%s: a value is one line", p.key.Name)
		}
		if err := p.key.Validate(p.value); err != nil {
			return fmt.Errorf("%s: %v", p.key.Name, err)
		}
	}
	b, err := config.ReadFile(path)
	if err != nil {
		return err
	}
	nb := b
	for _, p := range sets {
		nb = config.Set(nb, p.key.Name, p.value)
	}
	if _, err := config.Parse(nb); err != nil {
		return fmt.Errorf("%s: %v. Fix that first: %s", path, err, ui.Cyan("vmchamp self config edit"))
	}
	if string(nb) != string(b) {
		if err := config.WriteFile(path, nb); err != nil {
			return err
		}
	}
	for _, p := range sets {
		k, value := p.key, p.value
		if old := oldValue(b, k); old == value {
			fmt.Fprintf(w, "%s is %s already\n", k.Name, value)
		} else {
			fmt.Fprintf(w, "%s: %s → %s\n", k.Name, old, value)
			consequence(w, k)
		}
	}
	return nil
}

// configUnset removes the line that sets k from the file at path: the
// default is its value again.
func configUnset(w io.Writer, path string, k *config.Key) error {
	b, err := config.ReadFile(path)
	if err != nil {
		return err
	}
	nb, removed := config.Unset(b, k.Name)
	if removed == 0 {
		fmt.Fprintf(w, "%s is not set: it has its default, %s\n", k.Name, k.Default)
		return nil
	}
	old := oldValue(b, k)
	if err := config.WriteFile(path, nb); err != nil {
		return err
	}
	if old == k.Default {
		fmt.Fprintf(w, "%s: %s (default)\n", k.Name, k.Default)
		return nil
	}
	fmt.Fprintf(w, "%s: %s → %s (default)\n", k.Name, old, k.Default)
	consequence(w, k)
	return nil
}

// oldValue is the value of k in the file b; if b does not read, the
// default (all the host commands fail then: no machine has that value).
func oldValue(b []byte, k *config.Key) string {
	c, err := config.Parse(b)
	if err != nil {
		c = config.Default()
	}
	return k.Get(c)
}

// consequence says what a change of k means, if anything.
func consequence(w io.Writer, k *config.Key) {
	if k.Consequence != "" {
		ui.Hint(w, "%s", k.Consequence)
	}
}

// configEdit opens the file at path in $VISUAL or $EDITOR (else vi),
// first made of config.Template if it is not there. Once the editor is
// closed it checks the file: what does not read is said, with its line,
// and in a terminal the editor offered again; a key whose value changed
// says what that means.
func configEdit(ctx context.Context, w io.Writer, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, err = f.Write(config.Template())
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return err
	}
	before, err := config.ReadFile(path)
	if err != nil {
		return err
	}
	for {
		if err := runEditor(ctx, path); err != nil {
			return err
		}
		b, err := config.ReadFile(path)
		if err != nil {
			return err
		}
		if _, err := config.Parse(b); err != nil {
			fmt.Fprintf(w, "%s: %v\n", path, err)
		} else {
			for i := range config.Keys {
				k := &config.Keys[i]
				if old, now := oldValue(before, k), oldValue(b, k); old != now {
					fmt.Fprintf(w, "%s: %s → %s\n", k.Name, old, now)
					consequence(w, k)
				}
			}
			return nil
		}
		bad := fmt.Errorf("%s does not read. Every vmchamp command on the host fails until it does. %s fixes it", path, ui.Cyan("vmchamp self config edit"))
		if !ui.Interactive() {
			return bad
		}
		again, err := ui.Confirm(ctx, stdin, w, "Edit again?", true)
		if err != nil {
			return err
		}
		if !again {
			return bad
		}
	}
}
