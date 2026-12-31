package fork

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// Place is where the project goes on the target, as the target's vmchamp
// finds it for a manifest: its files there and what it knows there.
type Place struct {
	Host string // the target in the messages: TargetMark (tests: a name)
	// FromFile: the project comes from a file on this host
	// (File.Receive), which the messages then say.
	FromFile bool
	// Confirm, if not nil, is asked after Check and before a part is
	// read; its error ends the receive, nothing changed.
	Confirm func(*Plan) error
	// Dir is the project directory there (ResolveDir), "" for a
	// scratch machine.
	Dir                               string
	SettingsFile, RulesFile, HomeDir  string
	CustomFile                        string // project.CustomFile
	GroupsFile, FeaturesDir, Journals string // Journals: project.ForkDir
	// Settings is the settings file as the target writes it (the
	// caller rewrites what is the source host's: the engine's socket,
	// the directory in its first line).
	Settings string
	// MountsFile gets Mounts, the record of the real paths of the mounts
	// in Settings (project.MountsFile): only a copy on one host has some.
	MountsFile, Mounts string
	// There is what the target has of the project already: "settings",
	// "rules", "home", "machine" (nothing changes then: vmchamp rm it
	// there first, never replaced).
	There []string
	// NameTakenBy is another project of the target with the machine's
	// name, or with a machine of it: its directory, or "scratch"; ""
	// none.
	NameTakenBy string
	// Notes are the target's to say before anything comes (another
	// machine user, an engine that did not answer).
	Notes []string
	// RulesErrors parses rules as the target's netd would read them
	// with its groups and features and those to add: its errors. nil:
	// not looked at.
	RulesErrors func(rules string, groups []egress.Group, features map[string]string) []error
}

// ResolveDir is the project directory raw (Manifest.Dir) on the target,
// whose user's home is home: as scp takes it, ~ and ~/… in home, a
// relative path from it, an absolute one as it is; clean.
func ResolveDir(raw, home string) (string, error) {
	switch {
	case raw == "":
		return "", errors.New("no directory given")
	case raw == "~":
		raw = home
	case strings.HasPrefix(raw, "~/"):
		raw = filepath.Join(home, raw[2:])
	case strings.HasPrefix(raw, "~"):
		return "", fmt.Errorf("%s: ~user is not taken, name the path", raw)
	case !filepath.IsAbs(raw):
		raw = filepath.Join(home, raw)
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("%s is not an absolute path", raw)
	}
	raw = filepath.Clean(raw)
	if raw == "/" || raw == filepath.Clean(home) {
		return "", fmt.Errorf("%s cannot be a project directory", raw)
	}
	return raw, nil
}

// words are what the messages of a fork over ssh and from a file differ in.
type words struct{ there, your, yours string }

func (pl *Place) words() words {
	if pl.FromFile {
		return words{"here", "the file's", "the file's"}
	}
	return words{"there", "your", "yours"}
}

// Plan is what Check found the target will do.
type Plan struct {
	Groups   GroupPlan
	Features FeaturePlan
	Notes    []string
}

// room is what a part of n bytes needs free: a twentieth more and 64 MiB.
func room(n int64) int64 { return n + n/20 + 64<<20 }

// roomFiles is the most entries a part announced with n may bring.
func roomFiles(n int) int { return n + n/20 + 1024 }

// maxPart bounds what a manifest may announce (1 PiB, 2^40 entries): room
// must not overflow.
const maxPart = 1 << 50

// Check is the target's look before anything comes; it changes nothing. It
// refuses what is there already (another project with the name, the project,
// its directory), a group or feature of the same name but other content (all
// of them listed), rules that read worse there, and too little room (free: of
// a dir's filesystem, 0 unknown). An error is a *RemoteError.
func Check(m *Manifest, pl *Place, free func(dir string) int64) (*Plan, error) {
	p := &Plan{Notes: slices.Clone(pl.Notes)}
	if !project.ValidName(m.Name) || project.Reserved(m.Name) {
		return nil, &RemoteError{Msg: fmt.Sprintf("%q is not a machine name", m.Name)}
	}
	word := pl.words()
	if len(pl.There) > 0 {
		what, where, or := "a project in "+pl.Dir, pl.Dir, ""
		if pl.Dir == "" {
			// A scratch machine is its name: another one is a way out.
			what, where, or = "the scratch machine "+m.Name, m.Name, " (--name NEW gives the copy another name)"
		}
		return nil, &RemoteError{Msg: fmt.Sprintf("%s has %s already (its %s): fork never replaces it%s", pl.Host, what, strings.Join(pl.There, ", "), or),
			Fix: "vmchamp rm -m " + shq.Word(where)}
	}
	if pl.NameTakenBy != "" {
		return nil, &RemoteError{Msg: fmt.Sprintf("%s has another project named %s (%s): --name NEW gives the copy another name", pl.Host, m.Name, pl.NameTakenBy)}
	}
	if !m.Scratch {
		fi, err := os.Lstat(pl.Dir)
		switch {
		case m.NoDir && err != nil && pl.FromFile:
			return nil, &RemoteError{Msg: fmt.Sprintf("there is no %s: the file is without the project directory (--no-dir), so it must be there already", pl.Dir)}
		case m.NoDir && err != nil:
			return nil, &RemoteError{Msg: fmt.Sprintf("%s has no %s: with --no-dir it must be there already", pl.Host, pl.Dir)}
		case m.NoDir && !fi.IsDir():
			return nil, &RemoteError{Msg: fmt.Sprintf("%s on %s is not a directory", pl.Dir, pl.Host)}
		case !m.NoDir && err == nil && pl.FromFile:
			return nil, &RemoteError{Msg: fmt.Sprintf("%s is there already, and fork never writes into it: name another directory", pl.Dir)}
		case !m.NoDir && err == nil:
			return nil, &RemoteError{Msg: fmt.Sprintf("%s has %s already, and fork never writes into it: pass --no-dir if it is this project, else name another directory", pl.Host, pl.Dir)}
		case !m.NoDir && !errors.Is(err, fs.ErrNotExist):
			return nil, &RemoteError{Msg: fmt.Sprintf("%s on %s: %v", pl.Dir, pl.Host, err)}
		case !m.NoDir:
			parent := filepath.Dir(pl.Dir)
			if fi, err := os.Stat(parent); err != nil || !fi.IsDir() {
				return nil, &RemoteError{Msg: fmt.Sprintf("%s has no %s to put %s in", pl.Host, parent, filepath.Base(pl.Dir)), Fix: "mkdir -p " + shq.Word(parent)}
			}
		}
	}
	if !m.Scratch && !m.NoDir && m.Part(PartDir) == nil {
		return nil, &RemoteError{Msg: "the project directory was not sent"}
	}
	if (m.Scratch || m.NoDir) && m.Part(PartDir) != nil {
		return nil, &RemoteError{Msg: "a project directory was sent for none"}
	}
	cur, err := readOr(pl.GroupsFile)
	if err != nil {
		return nil, err
	}
	if p.Groups, err = PlanGroups(m.Groups, cur); err != nil {
		return nil, &RemoteError{Msg: err.Error()}
	}
	for n := range m.Features {
		if !guest.ValidName(n) {
			return nil, &RemoteError{Msg: fmt.Sprintf("%q is not a feature name", n)}
		}
	}
	p.Features = PlanFeatures(m.Features, func(n string) (string, bool) {
		b, err := os.ReadFile(filepath.Join(pl.FeaturesDir, n+guest.Ext))
		return string(b), err == nil
	})
	for _, n := range sortedKeys(p.Features.Add) {
		if _, err := guest.ParseFeature(n, []byte(p.Features.Add[n])); err != nil {
			return nil, &RemoteError{Msg: fmt.Sprintf("%s feature %s does not read on %s (%v): upgrade vmchamp %s to %s or newer", word.your, n, pl.Host, err, word.there, m.Version)}
		}
		if _, ok := guest.BuiltinSource(n); ok {
			return nil, &RemoteError{Msg: fmt.Sprintf("%s feature %s has the name of a built-in one on %s: rename it", word.your, n, pl.Host)}
		}
	}
	var clash []string
	clash = append(clash, p.Groups.Clash...)
	for _, f := range p.Features.Clash {
		clash = append(clash, "the feature "+f)
	}
	if len(clash) > 0 {
		return nil, &RemoteError{Msg: fmt.Sprintf("%s has its own %s, different from %s, and fork never changes them: make them the same, or rename yours", pl.Host, strings.Join(clash, ", "), word.yours)}
	}
	if m.Rules != nil && pl.RulesErrors != nil {
		if errs := pl.RulesErrors(*m.Rules, p.Groups.Add, p.Features.Add); len(errs) > m.RulesErrors {
			return nil, &RemoteError{Msg: fmt.Sprintf("the network rules do not read on %s (%v): upgrade vmchamp %s to %s or newer", pl.Host, errs[0], word.there, m.Version)}
		}
	}
	for _, g := range p.Groups.Add {
		p.Notes = append(p.Notes, "adds the global group "+g.Name)
	}
	for _, n := range sortedKeys(p.Features.Add) {
		p.Notes = append(p.Notes, "adds your feature "+n)
	}
	// Room: each part where it goes, two on one filesystem together.
	type need struct {
		dir   string
		bytes int64
	}
	var needs []need
	if pt := m.Part(PartHome); pt != nil {
		needs = append(needs, need{filepath.Dir(pl.HomeDir), pt.Bytes})
	}
	if pt := m.Part(PartDir); pt != nil && !m.Scratch && !m.NoDir {
		needs = append(needs, need{filepath.Dir(pl.Dir), pt.Bytes})
	}
	if len(needs) == 2 && SameFS(nearest(needs[0].dir), nearest(needs[1].dir)) {
		needs = []need{{needs[1].dir, needs[0].bytes + needs[1].bytes}}
	}
	for _, n := range needs {
		if f := free(n.dir); f > 0 && f < room(n.bytes) {
			return nil, &RemoteError{Msg: fmt.Sprintf("%s has too little room in %s: %d MiB free, %d MiB needed", pl.Host, n.dir, f>>20, room(n.bytes)>>20)}
		}
	}
	return p, nil
}

// nearest is dir, or its nearest parent that is there.
func nearest(dir string) string {
	for {
		if _, err := os.Stat(dir); err == nil {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir {
			return dir
		}
		dir = up
	}
}

// Receive is the target's end (vmchamp internal fork-receive): it reads the
// stream from in, answers on out, and puts the project where place says.
// Nothing is changed unless all came: the parts go into temp dirs beside
// where they go first. Those of a receive that broke off before are removed
// first.
func Receive(in io.Reader, out io.Writer, version string, place func(*Manifest) (*Place, error)) error {
	br := asBuffered(in)
	refuse := func(err error) error {
		r := Reply{Proto: Proto, Version: version, Error: err.Error()}
		var re *RemoteError
		if errors.As(err, &re) {
			r.Error, r.Fix = re.Msg, re.Fix
		}
		writeLine(out, r)
		return err
	}
	proto, err := readHello(br)
	if err != nil {
		return refuse(err)
	}
	if proto != Proto {
		return refuse(&RemoteError{Msg: fmt.Sprintf("fork needs the same vmchamp on both hosts; the target has %s", version)})
	}
	var m Manifest
	if err := readLine(br, &m); err != nil {
		return refuse(fmt.Errorf("the manifest: %w", err))
	}
	for i, pt := range m.Parts {
		if pt.Name != PartHome && pt.Name != PartDir || slices.IndexFunc(m.Parts[:i], func(q Part) bool { return q.Name == pt.Name }) >= 0 {
			return refuse(fmt.Errorf("the manifest: part %q", pt.Name))
		}
		if pt.Bytes < 0 || pt.Bytes > maxPart || pt.Files < 0 || int64(pt.Files) > maxPart>>10 {
			return refuse(fmt.Errorf("the manifest: part %q of %d bytes, %d files", pt.Name, pt.Bytes, pt.Files))
		}
	}
	pl, err := place(&m)
	if err != nil {
		return refuse(err)
	}
	var cleaned []string
	if pl.Journals != "" {
		cleaned, _ = CleanStale(pl.Journals)
	}
	plan, err := Check(&m, pl, FreeBytes)
	if err != nil {
		return refuse(err)
	}
	for _, d := range cleaned {
		plan.Notes = append(plan.Notes, "removed "+d+", left by a fork that broke off")
	}
	if pl.Confirm != nil {
		if err := pl.Confirm(plan); err != nil {
			return refuse(err)
		}
	}
	if err := writeLine(out, Reply{OK: true, Proto: Proto, Version: version, Notes: plan.Notes, Dir: pl.Dir}); err != nil {
		return err
	}
	var j *journal
	if len(m.Parts) > 0 {
		if j, err = openJournal(cmpOr(pl.Journals, filepath.Join(filepath.Dir(pl.HomeDir), ".fork"))); err != nil {
			return refuse(err)
		}
		defer j.close()
		defer j.cleanOnSignal()()
	}
	tmps := map[string]string{} // part → its temp dir
	for _, pt := range m.Parts {
		dest := pl.HomeDir
		if pt.Name == PartDir {
			dest = pl.Dir
		}
		if dest == "" {
			return refuse(fmt.Errorf("the manifest: part %q has no place here", pt.Name))
		}
		parent := filepath.Dir(dest)
		if pt.Name == PartHome {
			if err := os.MkdirAll(parent, 0o700); err != nil {
				return refuse(err)
			}
		}
		tmp, err := j.newTemp(parent, dest)
		if err != nil {
			return refuse(err)
		}
		if _, err := unpack(br, tmp, room(pt.Bytes), roomFiles(pt.Files)); err != nil {
			if !pl.FromFile && (errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)) {
				return refuse(fmt.Errorf("the connection broke while the %s was sent; nothing changed on %s: fork again", partWords(pt.Name), pl.Host))
			}
			return refuse(fmt.Errorf("nothing changed on %s: the %s: %w", pl.Host, partWords(pt.Name), err))
		}
		tmps[pt.Name] = tmp
	}
	if j != nil {
		j.mu.Lock() // a signal now waits for the commit
	}
	err = commit(&m, pl, plan, tmps)
	if j != nil {
		j.mu.Unlock()
	}
	if err != nil {
		return refuse(fmt.Errorf("nothing changed on %s: %w", pl.Host, err))
	}
	home := ""
	if tmps[PartHome] != "" {
		home = pl.HomeDir
	}
	return writeLine(out, Reply{OK: true, Proto: Proto, Version: version, Dir: pl.Dir, Home: home})
}

// partWords is how the messages name a part.
func partWords(name string) string {
	if name == PartDir {
		return "project directory"
	}
	return "home"
}

// commit puts the project in place: the directory and the home (renamed in
// from tmps, never over something there), groups and features, the rules, and
// the settings last: with them the target's vmchamp sees the project. On an
// error what it did is undone.
func commit(m *Manifest, pl *Place, plan *Plan, tmps map[string]string) (err error) {
	// Made while the question or the copy took its time: never replaced (the
	// dirs are not either, renameNoReplace).
	for path, ours := range map[string]bool{pl.SettingsFile: true, pl.RulesFile: m.Rules != nil, pl.CustomFile: m.Custom != nil, pl.MountsFile: true} {
		if ours && path != "" && fileThere(path) {
			return &os.LinkError{Op: "create", Old: path, New: path, Err: fs.ErrExist}
		}
	}
	var undo []func()
	defer func() {
		if err != nil {
			slices.Reverse(undo)
			for _, u := range undo {
				u()
			}
		}
	}()
	for _, part := range []string{PartDir, PartHome} {
		tmp := tmps[part]
		if tmp == "" {
			continue
		}
		dest := pl.HomeDir
		if part == PartDir {
			dest = pl.Dir
		} else if err := os.Chmod(tmp, 0o700); err != nil {
			// The home: only its user's, as start makes it.
			return err
		}
		if err := renameNoReplace(tmp, dest); err != nil {
			return err
		}
		undo = append(undo, func() { os.Rename(dest, tmp) })
	}
	if len(plan.Groups.Add) > 0 {
		cur, err := readOr(pl.GroupsFile)
		if err != nil {
			return err
		}
		had := fileThere(pl.GroupsFile)
		if err := fsutil.WriteFile(pl.GroupsFile, []byte(AppendGroups(cur, plan.Groups.Add, m.From)), 0o600); err != nil {
			return err
		}
		undo = append(undo, func() {
			if had {
				fsutil.WriteFile(pl.GroupsFile, []byte(cur), 0o600)
			} else {
				os.Remove(pl.GroupsFile)
			}
		})
	}
	for _, n := range sortedKeys(plan.Features.Add) {
		path := filepath.Join(pl.FeaturesDir, n+guest.Ext)
		if err := fsutil.WriteFile(path, []byte(plan.Features.Add[n]), 0o600); err != nil {
			return err
		}
		undo = append(undo, func() { os.Remove(path) })
	}
	if m.Rules != nil {
		if err := fsutil.WriteFile(pl.RulesFile, []byte(*m.Rules), 0o600); err != nil {
			return err
		}
		undo = append(undo, func() { os.Remove(pl.RulesFile) })
	}
	if m.Custom != nil && pl.CustomFile != "" {
		if err := fsutil.WriteFile(pl.CustomFile, []byte(*m.Custom), 0o644); err != nil {
			return err
		}
		undo = append(undo, func() { os.Remove(pl.CustomFile) })
	}
	if pl.MountsFile != "" {
		if err := fsutil.WriteFile(pl.MountsFile, []byte(pl.Mounts), 0o600); err != nil {
			return err
		}
		undo = append(undo, func() { os.Remove(pl.MountsFile) })
	}
	return fsutil.WriteFile(pl.SettingsFile, []byte(pl.Settings), 0o600)
}

// renameChecked renames from to to after a look that to is not there.
func renameChecked(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: fs.ErrExist}
	}
	return os.Rename(from, to)
}

func fileThere(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// readOr is path's content, "" if there is none.
func readOr(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
