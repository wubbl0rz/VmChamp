package hostgit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// A mounted project's .git is the machine's to write, and the user's own
// git on the host runs what is there. Seen lists what of it runs
// programs then, so that start and status can say when that changed
// (Changed): a machine may have planted it.

// running are the config keys whose value git runs (or that make it run
// more): hooks and fsmonitor, the ssh and pager and editor commands,
// filter and diff and merge drivers, includes (more config from a file),
// URL rewrites, credential helpers, signing programs, remote helpers,
// and shell aliases (alias.* starting with "!", picked out in Seen).
const running = `^(core\.(hookspath|fsmonitor|sshcommand|pager|editor|askpass|worktree|alternaterefscommand|gitproxy)$|sequence\.editor$|filter\.|diff\..*\.(textconv|command)$|merge\..*\.driver$|include\.|includeif\.|url\.|credential\.|gpg\..*program$|alias\.|remote\..*\.(uploadpack|receivepack|vcs|proxy)$|uploadpack\.|receive\.procreceiverefs$)`

// Seen is what in the repo at dir runs programs when git runs there: the
// hooks (each executable file or link in its hooks dir but the *.sample
// ones, with a hash of its content or the link's target) and the config
// of the repo's own (scope local or worktree) that runs programs. Lines
// "hook NAME HASH" and "config KEY=VALUE", sorted; nil when dir is no
// git work tree. Nothing it reads is followed out of the git dir: links
// are recorded, not opened.
func Seen(ctx context.Context, dir string) ([]string, error) {
	out, err := Command(ctx, dir, "rev-parse", "--is-inside-work-tree", "--absolute-git-dir").Output()
	if err != nil {
		return nil, nil // no repo (or no git): nothing git runs there
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 || lines[0] != "true" {
		return nil, nil
	}
	var seen []string
	hooks := filepath.Join(lines[1], "hooks")
	if fi, err := os.Lstat(hooks); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		to, _ := os.Readlink(hooks)
		seen = append(seen, "hook hooks link:"+to)
	} else if err == nil && fi.IsDir() {
		ents, err := os.ReadDir(hooks)
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			name := e.Name()
			if strings.HasSuffix(name, ".sample") {
				continue
			}
			if h := hookSum(filepath.Join(hooks, name)); h != "" {
				seen = append(seen, "hook "+name+" "+h)
			}
		}
	}
	cmd := Command(ctx, dir, "config", "--show-scope", "-z", "--get-regexp", running)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cout, err := cmd.Output()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1 && stderr.Len() == 0) {
		return nil, err
	}
	// -z: scope NUL key LF value NUL, ...
	parts := strings.Split(string(cout), "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		scope := parts[i]
		key, value, _ := strings.Cut(parts[i+1], "\n")
		if scope != "local" && scope != "worktree" {
			continue
		}
		if strings.HasPrefix(key, "alias.") && !strings.HasPrefix(strings.TrimSpace(value), "!") {
			continue
		}
		seen = append(seen, "config "+key+"="+value)
	}
	slices.Sort(seen)
	return seen, nil
}

// hookSum is what tells the hook at path: "link:TARGET" for a symlink,
// the sha256 of an executable file's content, "" for anything else
// (git runs only executable hooks).
func hookSum(path string) string {
	fi, err := os.Lstat(path)
	switch {
	case err != nil:
		return ""
	case fi.Mode()&fs.ModeSymlink != 0:
		to, _ := os.Readlink(path)
		return "link:" + to
	case !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0:
		return ""
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "unreadable"
	}
	defer f.Close()
	h := sha256.New()
	io.Copy(h, io.LimitReader(f, 16<<20))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// Changed is what of cur was not in prev: the hooks (".git/hooks/NAME")
// and config keys, each once. prev nil (none recorded yet): all of cur.
func Changed(prev, cur []string) []string {
	var names []string
	for _, l := range cur {
		if slices.Contains(prev, l) {
			continue
		}
		kind, rest, _ := strings.Cut(l, " ")
		n := rest
		if kind == "hook" {
			n, _, _ = strings.Cut(rest, " ")
			n = ".git/hooks/" + n
		} else {
			n, _, _ = strings.Cut(rest, "=")
		}
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}

// LoadSeen reads a record SaveSeen wrote; missing is nil, no error.
func LoadSeen(path string) ([]string, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var seen []string
	if err := json.Unmarshal(b, &seen); err != nil {
		return nil, false, err
	}
	return seen, true, nil
}

// SeenData is the record of seen, for SaveSeen's file.
func SeenData(seen []string) []byte {
	if seen == nil {
		seen = []string{}
	}
	b, _ := json.Marshal(seen)
	return append(b, '\n')
}
