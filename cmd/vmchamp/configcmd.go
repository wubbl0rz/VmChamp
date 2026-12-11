package main

// vmchamp self config: list, get, set, unset and edit vmchamp's own TOML
// config (project.ConfigFile). Setting a key changes only its line.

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

func configFlags() (fl *flag.FlagSet, unset *string) {
	fl = newFlags("self config")
	unset = fl.String("unset", "", "reset KEY to its default")
	return fl, unset
}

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
			commandError(fl.Name(), "--unset takes only the key")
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

type configPair struct {
	key   *config.Key
	value string
}

// configKey looks up name; an unknown key is a usage error.
func configKey(fl *flag.FlagSet, name string) *config.Key {
	k, err := config.Lookup(name)
	if err != nil {
		commandError(fl.Name(), "%v", err)
	}
	return k
}

// brokenConfig is the error for a config file that does not parse:
// "<path>: line N: …", fixed by vmchamp self config edit (ui.SplitFix).
func brokenConfig(path string, err error) error {
	return fmt.Errorf("%s: %w: %s", path, err, ui.Cyan("vmchamp self config edit"))
}

// readConfig reads and parses the file at path (nil if missing); a parse
// error points at config edit.
func readConfig(path string) ([]byte, *config.Config, error) {
	b, err := config.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	c, err := config.Parse(b)
	if err != nil {
		return nil, nil, brokenConfig(path, err)
	}
	return b, c, nil
}

// configList prints every key with its value, its source (file or
// default) and description.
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

func configGet(w io.Writer, path string, k *config.Key) error {
	_, c, err := readConfig(path)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, k.Get(c))
	return err
}

// configSet sets each key in the file at path (created if missing),
// changing only its line. All or nothing: an invalid value or a file that
// would not parse afterwards sets none.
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
		return brokenConfig(path, err)
	}
	if string(nb) != string(b) {
		if err := config.WriteFile(path, nb); err != nil {
			return err
		}
	}
	for _, p := range sets {
		k, value := p.key, p.value
		if old := oldValue(b, k); old == value {
			fmt.Fprintf(w, "%s is already %s\n", k.Name, value)
		} else {
			fmt.Fprintf(w, "%s: %s → %s\n", k.Name, old, value)
			consequence(w, k)
		}
	}
	return nil
}

// configUnset removes k's line, so k gets its default again.
func configUnset(w io.Writer, path string, k *config.Key) error {
	b, err := config.ReadFile(path)
	if err != nil {
		return err
	}
	nb, removed := config.Unset(b, k.Name)
	if removed == 0 {
		fmt.Fprintf(w, "%s is already the default, %s\n", k.Name, k.Default)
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

// oldValue is k's value in b; the default if b does not parse (host
// commands fail then, so no machine has that value).
func oldValue(b []byte, k *config.Key) string {
	c, err := config.Parse(b)
	if err != nil {
		c = config.Default()
	}
	return k.Get(c)
}

func consequence(w io.Writer, k *config.Key) {
	if k.Consequence != "" {
		ui.Hint(w, "%s", k.Consequence)
	}
}

// configEdit edits the file in $VISUAL or $EDITOR (else vi), created from
// config.Template if missing. Emptied, it is the template again, in the
// editor again with resetLines on top (taken out after). Afterwards it
// reports parse errors (offering to edit again if interactive) and the
// consequences of changed keys.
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
		if emptied(string(b)) {
			// Emptied: the template again, with resetLines on top.
			if err := config.WriteFile(path, append([]byte(resetLines), config.Template()...)); err != nil {
				return err
			}
			sayReset(w, path)
			continue
		}
		if s := withoutNotes(string(b)); s != string(b) {
			b = []byte(s)
			if err := config.WriteFile(path, b); err != nil {
				return err
			}
		}
		_, perr := config.Parse(b)
		if perr == nil {
			for i := range config.Keys {
				k := &config.Keys[i]
				if old, now := oldValue(before, k), oldValue(b, k); old != now {
					fmt.Fprintf(w, "%s: %s → %s\n", k.Name, old, now)
					consequence(w, k)
				}
			}
			return nil
		}
		bad := brokenConfig(path, perr)
		if !ui.Interactive() {
			return bad
		}
		ui.Error(w, bad)
		again, err := ui.Confirm(ctx, stdin, w, "open it again?", true)
		if err != nil {
			return err
		}
		if !again {
			return ui.ErrCancelled // the error is out already
		}
	}
}
