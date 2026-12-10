// Package hostgit runs git on the host for vmchamp (security audit
// HF-3). A project directory may have been mounted into a machine, so
// its .git/hooks and .git/config are the machine's. git on the host runs
// hooks, core.fsmonitor, filter drivers, ext:: remotes and whatever an
// insteadOf rewrites a URL to; vmchamp's git must not.
//
// So every git vmchamp runs on the host is Command's: with Safe (no
// hooks, no fsmonitor, no transport but ssh); remotes are given as URLs,
// never by name (whose url, pushurl, uploadpack, receivepack and vcs the
// repo's config sets); and CheckConfig first refuses a repo whose own
// config sets what -c cannot take back (filter drivers, textconv,
// includes, another work tree, URL rewrites).
//
// The user's own git on the host is not vmchamp's to guard: it runs
// hooks a machine wrote. vmchamp warns when such entries are new or
// changed (Scan, Diff); setting clone is the safe mode
// (docs/dev/host-trust.md).
package hostgit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Safe are the options before the subcommand of every git vmchamp runs
// on the host: given with -c, they win over every config file.
var Safe = []string{
	"-c", "core.hooksPath=/dev/null", // no hook runs
	"-c", "core.fsmonitor=false", // no fsmonitor program
	"-c", "core.sshCommand=ssh", // not the repo's (GIT_SSH_COMMAND still wins)
	"-c", "protocol.allow=never", // no transport but ssh: no ext::, file, ...
	"-c", "protocol.ssh.allow=always",
	"-c", "protocol.ext.allow=never",
}

// subFlags are the options Command puts right after these subcommands.
// A submodule's own config (.git/modules/NAME/config) is the machine's
// too, and CheckConfig does not read it: status would run its clean
// filters (git status in each submodule), fetch and push go into
// submodules on demand. Per-submodule settings (submodule.NAME.ignore,
// .fetchRecurseSubmodules, also from .gitmodules) win over a -c, the
// command line wins over them. push.gpgSign with gpg.program in the
// repo's config would run that program as soon as the receiving end
// (the machine's repo) asks for a push certificate.
var subFlags = map[string][]string{
	"status": {"--ignore-submodules=all"},
	"fetch":  {"--no-recurse-submodules"},
	"push":   {"--no-signed", "--no-recurse-submodules"},
}

// Command is git with Safe and args, in dir unless it is "". args[0]
// is the subcommand; subFlags's come right after it.
func Command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	a := append([]string(nil), Safe...)
	if dir != "" {
		a = append(a, "-C", dir)
	}
	if len(args) > 0 && subFlags[args[0]] != nil {
		args = append(append([]string{args[0]}, subFlags[args[0]]...), args[1:]...)
	}
	cmd := exec.CommandContext(ctx, "git", append(a, args...)...)
	// ssh's arguments as for OpenSSH, whatever ssh.variant says.
	cmd.Env = append(os.Environ(), "GIT_SSH_VARIANT=ssh")
	return cmd
}

// risky are the config keys that make git run a program or work on
// other files, and that no -c option can unset: filter drivers (status
// runs clean filters), diff textconv and external diff, merge drivers,
// includes (more of the same from a file of the machine's), another
// work tree or alternate refs command, URL rewrites (insteadOf
// applies to URLs on the command line too), and a remote named like a
// URL: git takes the remote of that name for a URL given on the command
// line (machineURL's "ALIAS:/work"), with its url, pushurl and vcs. A
// name with ":" is none git remote add takes.
const risky = `^(filter\.|diff\..*\.(textconv|command)$|merge\..*\.driver$|include\.|includeif\.|core\.(worktree|alternaterefscommand)$|url\.|remote\..*:)`

// CheckConfig refuses the repo at dir when its own config (scope local
// or worktree, the files in its git dir, which a machine may have
// written) sets a risky key. The user's global and system config are
// the user's: not looked at.
func CheckConfig(ctx context.Context, dir string) error {
	cmd := Command(ctx, dir, "config", "--show-scope", "--name-only", "--get-regexp", risky)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 && stderr.Len() == 0 {
		return nil // none set
	}
	if err != nil {
		return fmt.Errorf("git config in %s: %s", dir, strings.TrimSpace(stderr.String()+" "+err.Error()))
	}
	var keys []string
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		scope, key, ok := strings.Cut(l, "\t")
		if ok && (scope == "local" || scope == "worktree") {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return fmt.Errorf("the git repo in %s sets %s in its own config, which would make git on the host run a program or work elsewhere (a machine may have written it while the project was mounted): vmchamp runs no git there; check and remove them (git -C %s config --local --unset <key>), then try again", dir, strings.Join(keys, ", "), dir)
}
