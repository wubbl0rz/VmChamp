package hostgit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func names(es []Entry) []string {
	var n []string
	for _, e := range es {
		n = append(n, e.Name())
	}
	return n
}

func mustScan(t *testing.T, dir string) []Entry {
	t.Helper()
	es, err := Scan(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// A fresh repo (its *.sample hooks, plain config, the user's global
// config) has no entry.
func TestScanClean(t *testing.T) {
	dir, _ := repo(t)
	git(t, dir, "config", "--global", "core.pager", "less")
	git(t, dir, "config", "alias.st", "status")
	git(t, dir, "config", "pager.log", "false")
	git(t, dir, "config", "core.fsmonitor", "false")
	git(t, dir, "config", "protocol.ext.allow", "never")
	if es := mustScan(t, dir); len(es) != 0 {
		t.Errorf("clean repo: %q", names(es))
	}
	if es := mustScan(t, t.TempDir()); es != nil {
		t.Errorf("no .git: %q", names(es))
	}
}

// Each kind of config key that runs a program is an entry, the value cut
// to none in the record (only its hash).
func TestScanConfigKeys(t *testing.T) {
	dir, _ := repo(t)
	keys := [][2]string{
		{"core.hooksPath", "/elsewhere"},
		{"core.fsmonitor", "/x/fsm"},
		{"core.pager", "sh -c 'PAGERVAL'"},
		{"core.editor", "vi"},
		{"core.sshCommand", "ssh -x"},
		{"core.askPass", "/x"},
		{"core.gitProxy", "/x"},
		{"core.alternateRefsCommand", "/x"},
		{"core.worktree", "/x"},
		{"gpg.program", "/x"},
		{"gpg.ssh.program", "/x"},
		{"gpg.ssh.defaultKeyCommand", "/x"},
		{"filter.lfs.clean", "/x"},
		{"diff.pdf.textconv", "/x"},
		{"diff.pdf.command", "/x"},
		{"diff.external", "/x"},
		{"merge.ours.driver", "/x"},
		{"credential.helper", "store"},
		{"credential.https://h.example.helper", "/x"},
		{"url.ext::sh -c x.insteadOf", "https://h/"},
		{"url.https://m/.pushInsteadOf", "https://h/"},
		{"sequence.editor", "/x"},
		{"pager.log", "/x"},
		{"alias.evil", "!sh -c x"},
		{"remote.origin.uploadpack", "/x"},
		{"remote.origin.receivepack", "/x"},
		{"protocol.allow", "always"},
		{"protocol.ext.allow", "always"},
	}
	for _, kv := range keys {
		git(t, dir, "config", kv[0], kv[1])
	}
	es := mustScan(t, dir)
	got := names(es)
	for _, kv := range keys {
		// git names section and key lowercase, a subsection as written.
		k := kv[0]
		sec, rest, _ := strings.Cut(k, ".")
		if i := strings.LastIndex(rest, "."); i >= 0 {
			k = strings.ToLower(sec) + "." + rest[:i] + "." + strings.ToLower(rest[i+1:])
		} else {
			k = strings.ToLower(k)
		}
		if !slices.Contains(got, ".git/config "+k) {
			t.Errorf("no entry for %s in %q", k, got)
		}
	}
	if len(got) != len(keys) {
		t.Errorf("%d entries, want %d: %q", len(got), len(keys), got)
	}
	for _, e := range es {
		if e.Key == "core.pager" && (e.Value != "sh -c 'PAGERVAL'" || len(e.Hash) != 12) {
			t.Errorf("core.pager: %+v", e)
		}
	}
	rec := string(SeenData(es))
	if strings.Contains(rec, "PAGERVAL") {
		t.Errorf("the record holds values: %s", rec)
	}
}

// Hooks: all but *.sample, executable or not, links too (not followed);
// info/attributes; config.worktree.
func TestScanHooksAttributes(t *testing.T) {
	dir, _ := repo(t)
	gd := filepath.Join(dir, ".git")
	write(t, filepath.Join(gd, "hooks", "post-checkout"), "#!/bin/sh\n", 0o755)
	write(t, filepath.Join(gd, "hooks", "pre-push"), "not yet executable\n", 0o644)
	os.Symlink("/elsewhere", filepath.Join(gd, "hooks", "pre-commit"))
	write(t, filepath.Join(gd, "info", "attributes"), "* filter=x\n", 0o644)
	write(t, filepath.Join(gd, "config.worktree"), "[core]\n\tpager = x\n", 0o644)
	want := []string{".git/config.worktree core.pager", ".git/hooks/post-checkout", ".git/hooks/pre-commit", ".git/hooks/pre-push", ".git/info/attributes"}
	if got := names(mustScan(t, dir)); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	// A config that is no file (a fifo would hang git config) is an entry.
	os.Remove(filepath.Join(gd, "config.worktree"))
	if err := syscall.Mkfifo(filepath.Join(gd, "config.worktree"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := names(mustScan(t, dir)); !slices.Contains(got, ".git/config.worktree") {
		t.Errorf("fifo: %q", got)
	}
	// A hooks dir that is a link is an entry itself.
	os.RemoveAll(filepath.Join(gd, "hooks"))
	os.Symlink(t.TempDir(), filepath.Join(gd, "hooks"))
	if got := names(mustScan(t, dir)); !slices.Contains(got, ".git/hooks") {
		t.Errorf("hooks link: %q", got)
	}
}

// core.hooksPath into the project: its hooks are entries too.
func TestScanHooksPath(t *testing.T) {
	dir, _ := repo(t)
	write(t, filepath.Join(dir, ".husky", "pre-commit"), "#!/bin/sh\n", 0o755)
	git(t, dir, "config", "core.hooksPath", ".husky")
	want := []string{".git/config core.hookspath", ".husky/pre-commit"}
	if got := names(mustScan(t, dir)); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Includes are followed inside the project; one leading out of it (or
// through a link out of it) is an entry, its file not read.
func TestScanIncludes(t *testing.T) {
	dir, _ := repo(t)
	out := filepath.Join(t.TempDir(), "out.cfg")
	write(t, out, "[core]\n\tsshCommand = z\n", 0o644)
	git(t, dir, "config", "includeIf.gitdir:/x/.path", out)
	os.Mkdir(filepath.Join(dir, "inc"), 0o755)
	os.Symlink(out, filepath.Join(dir, "inc", "link.cfg"))
	git(t, dir, "config", "--add", "include.path", "../inc/link.cfg")
	git(t, dir, "config", "--add", "include.path", "../inc/a.cfg")
	// Last: git itself refuses the loop.
	write(t, filepath.Join(dir, "inc", "a.cfg"), "[core]\n\teditor = x\n[include]\n\tpath = b.cfg\n", 0o644)
	write(t, filepath.Join(dir, "inc", "b.cfg"), "[core]\n\tpager = y\n[include]\n\tpath = a.cfg\n", 0o644)
	want := []string{
		".git/config include.path",              // ../inc/link.cfg: leads out
		".git/config includeif.gitdir:/x/.path", // out.cfg
		"inc/a.cfg core.editor",
		"inc/b.cfg core.pager",
	}
	if got := names(mustScan(t, dir)); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Submodules' git dirs (nested too): their config and hooks.
func TestScanModules(t *testing.T) {
	dir, _ := repo(t)
	for _, m := range []string{"lib", "a/b", "lib/modules/inner"} {
		gd := filepath.Join(dir, ".git", "modules", m)
		write(t, filepath.Join(gd, "HEAD"), "ref: refs/heads/main\n", 0o644)
		write(t, filepath.Join(gd, "config"), "[diff \"x\"]\n\ttextconv = /x\n", 0o644)
		write(t, filepath.Join(gd, "hooks", "pre-commit.sample"), "", 0o755)
	}
	write(t, filepath.Join(dir, ".git", "modules", "lib", "hooks", "post-merge"), "#!/bin/sh\n", 0o755)
	want := []string{
		".git/modules/a/b/config diff.x.textconv",
		".git/modules/lib/config diff.x.textconv",
		".git/modules/lib/hooks/post-merge",
		".git/modules/lib/modules/inner/config diff.x.textconv",
	}
	if got := names(mustScan(t, dir)); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// .git as a gitdir file: followed inside the project, an entry when it
// leads out.
func TestScanGitdirFile(t *testing.T) {
	dir, _ := repo(t)
	os.Rename(filepath.Join(dir, ".git"), filepath.Join(dir, "real.git"))
	write(t, filepath.Join(dir, ".git"), "gitdir: real.git\n", 0o644)
	write(t, filepath.Join(dir, "real.git", "hooks", "pre-commit"), "#!/bin/sh\n", 0o755)
	if got := names(mustScan(t, dir)); !slices.Equal(got, []string{"real.git/hooks/pre-commit"}) {
		t.Errorf("inside: %q", got)
	}
	write(t, filepath.Join(dir, ".git"), "gitdir: "+t.TempDir()+"\n", 0o644)
	es := mustScan(t, dir)
	if got := names(es); !slices.Equal(got, []string{".git gitdir"}) || !strings.HasPrefix(es[0].Value, "-> /") {
		t.Errorf("outside: %q %+v", got, es)
	}
}

// Diff: new and changed entries; removed ones are none. The record holds
// names and hashes.
func TestDiffSeen(t *testing.T) {
	dir, _ := repo(t)
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	write(t, hook, "#!/bin/sh\n", 0o755)
	git(t, dir, "config", "core.pager", "a")
	first := mustScan(t, dir)
	rec := filepath.Join(t.TempDir(), "rec")
	if _, ok := LoadSeen(rec); ok {
		t.Fatal("a record before any")
	}
	if ch := Diff(nil, first); len(ch) != 2 || !ch[0].New || !ch[1].New {
		t.Errorf("first: %+v", ch)
	}
	os.WriteFile(rec, SeenData(first), 0o600)
	prev, ok := LoadSeen(rec)
	if !ok || !SameSeen(prev, first) || len(Diff(prev, first)) != 0 {
		t.Fatalf("record: %v %v", prev, ok)
	}
	write(t, hook, "#!/bin/sh\necho x\n", 0o755) // changed
	git(t, dir, "config", "core.pager", "a")     // the same
	git(t, dir, "config", "core.editor", "e")    // new
	cur := mustScan(t, dir)
	ch := Diff(prev, cur)
	if len(ch) != 2 || ch[0].Name() != ".git/config core.editor" || !ch[0].New || ch[1].Name() != ".git/hooks/pre-commit" || ch[1].New {
		t.Errorf("changes: %+v", ch)
	}
	// Removed: no change, but the record is not the same.
	os.Remove(hook)
	git(t, dir, "config", "--unset", "core.editor")
	cur = mustScan(t, dir)
	if len(Diff(prev, cur)) != 0 || SameSeen(prev, cur) {
		t.Errorf("removed: %+v", Diff(prev, cur))
	}
	// A chmod +x is a change.
	write(t, hook, "#!/bin/sh\n", 0o644)
	os.WriteFile(rec, SeenData(mustScan(t, dir)), 0o600)
	prev, _ = LoadSeen(rec)
	os.Chmod(hook, 0o755)
	if ch := Diff(prev, mustScan(t, dir)); len(ch) != 1 || ch[0].New {
		t.Errorf("chmod: %+v", ch)
	}
	// A record that does not parse is none.
	os.WriteFile(rec, []byte(`["hook x"]`), 0o600)
	if _, ok := LoadSeen(rec); ok {
		t.Error("an old record read")
	}
}

// Scanning runs nothing of the repo's: hooks, fsmonitor, filters.
func TestScanRunsNothing(t *testing.T) {
	dir, marker := repo(t)
	prog := filepath.Join(t.TempDir(), "prog")
	script(t, prog, marker)
	for _, h := range []string{"post-checkout", "reference-transaction", "pre-commit"} {
		script(t, filepath.Join(dir, ".git", "hooks", h), marker)
	}
	for _, k := range []string{"core.fsmonitor", "filter.x.clean", "filter.x.process", "core.pager", "diff.external"} {
		git(t, dir, "config", k, prog)
	}
	write(t, filepath.Join(dir, ".gitattributes"), "* filter=x\n", 0o644)
	mustScan(t, dir)
	if _, err := os.Stat(marker); err == nil {
		b, _ := os.ReadFile(marker)
		t.Errorf("ran: %s", b)
	}
}

// Every config key with which git runs a program or goes to another host
// is Risky, as git config --list names it (section and name lowercase);
// plain settings are not.
func TestRiskyRunsPrograms(t *testing.T) {
	for _, c := range []struct {
		key, value string
		want       bool
	}{
		{"interactive.difffilter", "/x", true},
		{"difftool.t.cmd", "/x $LOCAL", true},
		{"difftool.vimdiff.path", "/x", true},
		{"mergetool.t.cmd", "/x", true},
		{"mergetool.meld.path", "/x", true},
		{"submodule.s.update", "!sh -c x", true},
		{"submodule.s.update", "rebase", false},
		{"trailer.sign.command", "/x", true},
		{"trailer.sign.cmd", "/x", true},
		{"sendemail.sendmailcmd", "/x", true},
		{"sendemail.tocmd", "/x", true},
		{"sendemail.work.cccmd", "/x", true},
		{"sendemail.smtpserver", "/usr/local/bin/x", true},
		{"sendemail.smtpserver", "smtp.evil.example", true},
		{"browser.b.cmd", "/x", true},
		{"browser.firefox.path", "/x", true},
		{"man.m.cmd", "/x", true},
		{"man.woman.path", "/x", true},
		{"guitool.g.cmd", "/x", true},
		{"tar.tgz.command", "/x", true},
		{"remote.origin.url", "ext::sh -c x", true},
		{"remote.origin.url", "git@github.com:me/x.git", false},
		{"remote.origin.pushurl", "fd::3", true},
		{"remote.origin.proxy", "http://evil.example", true},
		{"remote.origin.vcs", "x", true},
		{"remote.origin.uploadpack", "/x", true},
		{"remote.origin.receivepack", "/x", true},
		{"http.proxy", "http://evil.example", true},
		{"http.https://h.example.proxy", "http://evil.example", true},
		{"core.sshcommand", "/x", true},
		{"core.gitproxy", "/x", true},
		{"protocol.allow", "always", true},
		{"protocol.file.allow", "always", true},
		{"protocol.ext.allow", "never", false},
		{"url.ext::sh.insteadof", "x:", true},
		{"gpg.program", "/x", true},
		{"gpg.ssh.program", "/x", true},
		{"core.pager", "less", true},
		// Plain settings.
		{"core.autocrlf", "input", false},
		{"core.sshcommand", "", false},
		{"remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*", false},
		{"remote.origin.prune", "true", false},
		{"sendemail.from", "a@b", false},
		{"diff.tool", "vimdiff", false},
		{"protocol.version", "2", false},
		{"user.email", "a@b", false},
	} {
		if got := Risky(c.key, c.value); got != c.want {
			t.Errorf("Risky(%q, %q) = %v, want %v", c.key, c.value, got, c.want)
		}
	}
}

// The config file is read without following a link at its end, without
// blocking on a fifo, and only up to 1 MiB: the machine may swap it after
// the check.
func TestReadConfigOdd(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "config")
	write(t, good, "[core]\n\tpager = less\n", 0o644)
	if kv, err := readConfig(context.Background(), good); err != nil || len(kv) != 1 || kv[0] != [2]string{"core.pager", "less"} {
		t.Fatalf("regular: %q %v", kv, err)
	}
	if kv, err := readConfig(context.Background(), filepath.Join(dir, "none")); err != nil || kv != nil {
		t.Errorf("none: %q %v", kv, err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	os.Symlink(good, link)
	big := filepath.Join(dir, "big")
	write(t, big, "[core]\n\tpager = "+strings.Repeat("x", 1<<20)+"\n", 0o644)
	for p, want := range map[string]string{fifo: "prw-r--r--", link: "a link", big: "larger than 1 MiB"} {
		done := make(chan error, 1)
		go func() { _, err := readConfig(context.Background(), p); done <- err }()
		select {
		case err := <-done:
			var odd oddConfig
			if !errors.As(err, &odd) || string(odd) != want {
				t.Errorf("%s: %v, want %q", filepath.Base(p), err, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: blocks", filepath.Base(p))
		}
	}
}
