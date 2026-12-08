// Package runcfg holds what `vmchamp start` needs on the host: memory sizes,
// the vmchamp ssh key and the ssh config entry. Stdlib only, and shq.
package runcfg

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// ParseMemory accepts "512m", "4g", "4096" (plain numbers are MiB, like in a
// Smolfile), also as "512 MiB", "9.5 GiB" or "4gb", and returns bytes, a
// whole number of MiB. Empty means 0 (engine default).
func ParseMemory(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	mult := float64(1 << 20)
	num := strings.ToLower(strings.TrimSpace(s))
	num = strings.TrimSuffix(strings.TrimSuffix(num, "b"), "i")
	switch {
	case strings.HasSuffix(num, "g"):
		mult, num = 1<<30, strings.TrimSuffix(num, "g")
	case strings.HasSuffix(num, "m"):
		num = strings.TrimSuffix(num, "m")
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(num), 64)
	b := int64(n * mult)
	if err != nil || b <= 0 || b%(1<<20) != 0 || float64(b) != n*mult {
		return 0, fmt.Errorf("memory %q: want e.g. 4096, 512m or 4g", s)
	}
	return b, nil
}

// HostMemory is the host's memory (MemTotal) in bytes, 0 if unknown.
func HostMemory() int64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	return parseMemTotal(f)
}

// parseMemTotal reads MemTotal from /proc/meminfo, in bytes; 0 if it is
// not there.
func parseMemTotal(r io.Reader) int64 {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		// MemTotal:       32617348 kB
		if f := strings.Fields(sc.Text()); len(f) >= 2 && f[0] == "MemTotal:" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			return kb << 10
		}
	}
	return 0
}

// SSHHost is one ~/.ssh/config entry.
type SSHHost struct {
	// Name is the project's name; the entry's hosts are Alias(Name),
	// OpenAlias(Name) and RootAlias(Name).
	Name         string
	User         string
	Port         int    // on 127.0.0.1, unless ProxyCommand
	IdentityFile string // optional
	ForwardAgent bool   // forward the host's ssh agent (vmchamp setup)
	// RootIdentityFile is the root key (EnsureRootKey): with it, the
	// entry has RootAlias too, root's login with that key alone.
	RootIdentityFile string
	// ProxyCommand, if set, is how ssh reaches the machine instead of
	// HostName and Port (see ProxyCommand).
	ProxyCommand string
	// HostKeyAlias names the machine's host key in KnownHostsFile, the
	// machine's own known_hosts with the key vmchamp made for it and pins
	// (audit VM-F3); ssh refuses any other key.
	HostKeyAlias   string
	KnownHostsFile string
}

// AliasSuffix ends every ssh alias vmchamp writes: NAME.vmchamp, never a
// bare NAME, so a project never takes (or shadows) the name of a real
// host in the user's ssh config or network.
const AliasSuffix = ".vmchamp"

// Alias is the ssh alias of project name's machine (ssh NAME.vmchamp).
// The machine's hostname stays the plain name; only ssh sees the suffix.
func Alias(name string) string { return name + AliasSuffix }

// OpenAlias is the alias the bridge gives editors (vmchamp-open,
// open.NAME.vmchamp): the machine's entry, but never with the host's ssh
// agent, even where the user forwards it (SSHHost.ForwardAgent). The
// guest decides when it asks for an editor, so it must not get a
// connection with the agent that way; only ssh sessions the user starts
// take it along. Project names have no dot, so this never names another
// machine.
func OpenAlias(name string) string { return "open." + Alias(name) }

// RootAlias is the alias for root in project name's machine (ssh
// root.NAME.vmchamp): the machine's entry as root, with the root key only
// (IdentitiesOnly, never what an agent offers) and never the host's ssh
// agent, so nothing in the machine gets an agent that could log it in as
// root. A prefix, not NAME.root.vmchamp: ssh NAME<Tab> completes to the
// one alias NAME.vmchamp, and .vmchamp stays the last label.
func RootAlias(name string) string { return "root." + Alias(name) }

// SSHConfig renders the entry: Alias(h.Name), its OpenAlias and, with
// h.RootIdentityFile, its RootAlias.
//
// X11: the machine's sshd allows forwarding, but no entry turns it on;
// the user asks for it per session (ssh -X NAME.vmchamp, ssh -Y ...).
// Every entry says ForwardX11Trusted no, ahead of the "yes" Debian's and
// Ubuntu's /etc/ssh/ssh_config have, so that -X is untrusted forwarding
// (the X security extension) on every host and only -Y is trusted, which
// gives anything in the machine the host's display: keystrokes and
// screenshots. OpenAlias and RootAlias also say ForwardX11 no outright,
// ahead of a "Host *" with ForwardX11 yes: the guest decides when an
// editor connects, and root needs no display; ssh -X root.NAME.vmchamp
// still
// works (the command line comes first).
//
// The host key is pinned (audit VM-F3): StrictHostKeyChecking yes with
// the machine's own known_hosts (h.KnownHostsFile, the key vmchamp made
// for the machine, under h.HostKeyAlias), no global one, no updates: a
// local user who took the machine's port on 127.0.0.1 gets no login,
// nothing typed and no agent. A machine made anew has a new key, which
// start writes into that file: no prompt.
//
// Pinned against a "Host *" of the user's after the Include (ssh takes
// the first value it finds; security audit LV-2): ForwardAgent in every
// block (the main one "yes" only with h.ForwardAgent), and ProxyJump
// none where the entry connects to 127.0.0.1 itself (a jump host's
// 127.0.0.1 would be another machine; with ProxyCommand that comes
// first anyway). Not pinned: forwardings (LocalForward, RemoteForward,
// DynamicForward add up, and ClearAllForwardings would drop those on the
// command line too: vmchamp-forward's, an editor's -D), LocalCommand
// (runs on the host, the user's own), SendEnv: the user's choice for
// every host. ForwardX11 is a feature (ssh -X NAME.vmchamp), see above.
//
// The paths (IdentityFile) are quoted for ssh and their % doubled; Check
// refuses what cannot be quoted.
func SSHConfig(h SSHHost) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# managed by vmchamp: %s\n", h.Name)
	agent := "no"
	if h.ForwardAgent {
		agent = "yes"
	}
	hostBlock(&b, Alias(h.Name), h, agent, "")
	b.WriteString("\n# for editors vmchamp-open starts: never the ssh agent\n")
	// "no" outright, ahead of any "Host *" with ForwardAgent yes in the
	// user's config: the first value ssh finds wins.
	hostBlock(&b, OpenAlias(h.Name), h, "no", "no")
	if h.RootIdentityFile != "" {
		b.WriteString("\n# root in the machine: only with the root key, never the ssh agent\n")
		r := h
		r.User, r.IdentityFile = "root", h.RootIdentityFile
		hostBlock(&b, RootAlias(h.Name), r, "no", "no")
	}
	return b.String()
}

// hostBlock writes one Host block of h, named alias; agent is its
// ForwardAgent, x11 its ForwardX11, "" for none.
func hostBlock(b *strings.Builder, alias string, h SSHHost, agent, x11 string) {
	fmt.Fprintf(b, "Host %s\n", alias)
	if h.ProxyCommand != "" {
		fmt.Fprintf(b, "  ProxyCommand %s\n", h.ProxyCommand)
	} else {
		b.WriteString("  HostName 127.0.0.1\n")
		fmt.Fprintf(b, "  Port %d\n", h.Port)
		b.WriteString("  ProxyJump none\n")
	}
	fmt.Fprintf(b, "  User %s\n", h.User)
	if h.IdentityFile != "" {
		fmt.Fprintf(b, "  IdentityFile %s\n", configPath(h.IdentityFile))
		b.WriteString("  IdentitiesOnly yes\n")
	}
	if agent != "" {
		fmt.Fprintf(b, "  ForwardAgent %s\n", agent)
	}
	if x11 != "" {
		fmt.Fprintf(b, "  ForwardX11 %s\n", x11)
	}
	b.WriteString("  ForwardX11Trusted no\n")
	if h.HostKeyAlias != "" {
		fmt.Fprintf(b, "  HostKeyAlias %s\n", h.HostKeyAlias)
	}
	b.WriteString("  StrictHostKeyChecking yes\n")
	// None: no key is known, every connection is refused.
	known := "/dev/null"
	if h.KnownHostsFile != "" {
		known = configPath(h.KnownHostsFile)
	}
	fmt.Fprintf(b, "  UserKnownHostsFile %s\n", known)
	b.WriteString("  GlobalKnownHostsFile /dev/null\n")
	b.WriteString("  UpdateHostKeys no\n")
	b.WriteString("  CheckHostIP no\n")
	b.WriteString("  LogLevel ERROR\n")
}

// configPath is path as an argument in ssh's config: in double quotes
// (a space), "%" doubled (ssh expands %d, %u, ... in IdentityFile).
// Check refuses what this cannot quote.
func configPath(path string) string {
	return `"` + strings.ReplaceAll(path, "%", "%%") + `"`
}

// Check refuses an entry whose paths configPath cannot put in ssh's
// config as they are: a control char (a newline would add lines), a
// double quote or backslash (ssh's own quoting), "${" (ssh expands
// environment variables there, with no way to escape it).
func (h SSHHost) Check() error {
	if h.HostKeyAlias == "" || strings.ContainsFunc(h.HostKeyAlias, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '_')
	}) {
		return fmt.Errorf("the host key alias %q: want letters, digits, - . _", h.HostKeyAlias)
	}
	if h.KnownHostsFile == "" {
		return errors.New("no known_hosts file for the machine's host key")
	}
	for _, p := range []string{h.IdentityFile, h.RootIdentityFile, h.KnownHostsFile} {
		bad := strings.ContainsAny(p, "\"\\") || strings.Contains(p, "${")
		for _, r := range p {
			if r < 0x20 || r == 0x7f {
				bad = true
			}
		}
		if bad {
			return fmt.Errorf("the key %q: ssh's config cannot name it (a control char, \", \\ or ${ in its path): move vmchamp's dirs (HOME, XDG_DATA_HOME or VMCHAMP_DIR) to a plainer path", p)
		}
	}
	return nil
}

// ProxyCommand is argv as an ssh ProxyCommand: each word quoted for sh,
// which ssh runs it with, and "%" doubled, which ssh would expand.
func ProxyCommand(argv ...string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = strings.ReplaceAll(shq.Word(a), "%", "%%")
	}
	return strings.Join(q, " ")
}

// IncludeLine is what ~/.ssh/config needs (at the top) to pick up the entries.
const IncludeLine = "Include ~/.ssh/vmchamp/*.conf"

// HasInclude reports whether an ssh config already includes vmchamp entries.
func HasInclude(config string) bool {
	for _, line := range strings.Split(config, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && strings.EqualFold(f[0], "Include") && strings.Contains(line, "vmchamp/") {
			return true
		}
	}
	return false
}

// EnsureInclude puts IncludeLine at the top of home's ~/.ssh/config
// (where it applies to every host), unless the file includes vmchamp's
// entries already; it creates ~/.ssh and the file if need be, and reports
// whether it added the line. The rest of the file stays as it was: a copy
// is written beside it and renamed over it, so a failure never leaves it
// half written, and a symlinked config (dotfiles) stays a link, its
// target replaced, with the target's permissions.
func EnsureInclude(home string) (bool, error) {
	path := filepath.Join(home, ".ssh", "config")
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if HasInclude(string(b)) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	err = writeSSHConfig(path, withInclude(string(b)))
	return err == nil, err
}

// includeComment is the line EnsureInclude puts above IncludeLine.
const includeComment = "# vmchamp's machines, for ssh <name>.vmchamp and editors"

// withInclude is config with IncludeLine (and includeComment) at the top.
func withInclude(config string) string {
	head := includeComment + "\n" + IncludeLine + "\n"
	if len(config) > 0 {
		head += "\n"
	}
	return head + config
}

// writeSSHConfig replaces the ssh config at path with content: a copy is
// written beside it and renamed over it, so a failure never leaves it
// half written, and a symlinked config (dotfiles) stays a link, its
// target replaced, with the target's permissions.
func writeSSHConfig(path, content string) error {
	mode := fs.FileMode(0o600)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config.vmchamp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // after the rename: nothing there
	_, err = tmp.WriteString(content)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	return err
}

// SSHDir is where vmchamp keeps its key and the ssh config entries.
func SSHDir(home string) string { return filepath.Join(home, ".ssh", "vmchamp") }

// EnsureKey returns vmchamp's own ssh key pair (private key path, public
// key), creating it with ssh-keygen on first use. A dedicated key without
// passphrase keeps `start` non-interactive and leaves the user's keys alone.
func EnsureKey(home string) (string, string, error) {
	return ensureKey(SSHDir(home), "id_ed25519", "vmchamp")
}

// EnsureRootKey returns the root key pair in dir (project.KeysDir), made
// on first use like EnsureKey's: one for all of the user's machines, as
// that one is, with which ssh logs in as root (RootAlias). Not in
// ~/.ssh, where ssh-add or a key manager might load it into the agent,
// and an agent forwarded into a machine would carry it there.
func EnsureRootKey(dir string) (string, string, error) {
	return ensureKey(dir, rootKeyName, "vmchamp root")
}

// RootKeyFile is the private root key EnsureRootKey makes in dir.
func RootKeyFile(dir string) string { return filepath.Join(dir, rootKeyName) }

const rootKeyName = "root_ed25519"

// ensureKey returns the key pair name in dir, made if need be.
func ensureKey(dir, name, comment string) (string, string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	priv := filepath.Join(dir, name)
	if _, err := os.Stat(priv + ".pub"); err != nil {
		if err := makeKey(dir, priv, comment); err != nil {
			return "", "", err
		}
	}
	pub, err := os.ReadFile(priv + ".pub")
	if err != nil {
		return "", "", err
	}
	return priv, strings.TrimSpace(string(pub)), nil
}

// makeKey runs ssh-keygen for priv unless it is there, maybe made by
// another vmchamp meanwhile (two first starts at once): they take turns
// on a lock file beside it, so ssh-keygen never finds the other's key
// (it would ask whether to overwrite it, and fail without a terminal)
// and the pair is whole once the lock is free. A private key without
// its .pub stays as it is (check says how to make the .pub).
func makeKey(dir, priv, comment string) error {
	l, err := os.OpenFile(filepath.Join(dir, "key.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	if _, err := os.Stat(priv); err == nil {
		return nil
	}
	out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", comment, "-f", priv).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ssh-keygen: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
