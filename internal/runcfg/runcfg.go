// Package runcfg holds what `vmchamp start` needs on the host: memory sizes,
// the vmchamp ssh key and the ssh config entry.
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
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/project"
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

// parseMemTotal reads MemTotal from /proc/meminfo, in bytes; 0 if missing.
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
	// Name is the project's name; the entry's hosts are Alias(Setup,
	// Name), OpenAlias(Setup, Name) and RootAlias(Setup, Name).
	Name string
	// Setup is the ID of the setup the entry is of (Setup.ID): "" for
	// the default one.
	Setup        string
	User         string
	Port         int    // on 127.0.0.1, unless ProxyCommand
	IdentityFile string // optional
	// AgentSocket, if set, is the agent ssh forwards: the socket of the
	// machine's proxy of vmchamp's own agent (auth = ssh, package
	// sshagent). Never the host's own agent.
	AgentSocket string
	// RootIdentityFile is the root key (EnsureRootKey): with it, the
	// entry has RootAlias too, root's login with that key alone.
	RootIdentityFile string
	// ProxyCommand, if set, is how ssh reaches the machine instead of
	// HostName and Port (see ProxyCommand).
	ProxyCommand string
	// HostKeyAlias names the machine's pinned host key in KnownHostsFile,
	// its own known_hosts (audit VM-F3); ssh refuses any other key.
	HostKeyAlias   string
	KnownHostsFile string
}

// AliasSuffix ends every ssh alias vmchamp writes, so a project never
// shadows a real host's name in the user's ssh config or network.
const AliasSuffix = ".vmchamp"

// Alias is the ssh alias of project name's machine in the setup with ID
// id (Setup.ID): ssh NAME.vmchamp in the default setup, NAME.ID.vmchamp
// in another one, so two setups' machines of the same name never share
// an alias. The ID goes in the middle: ssh NAME<Tab> still completes.
// The machine's hostname stays the plain name; only ssh sees the rest.
func Alias(id, name string) string {
	if id == "" {
		return name + AliasSuffix
	}
	return name + "." + id + AliasSuffix
}

// OpenAlias is the alias editors started by vmchamp-open use: never with
// an ssh agent, even with SSHHost.AgentSocket, since the guest
// decides when such a connection happens; only sessions the user starts
// get the agent. Project names have no dot, so it never names another
// machine.
func OpenAlias(id, name string) string { return "open." + Alias(id, name) }

// RootAlias is the alias for root in project name's machine: the root key
// only (IdentitiesOnly) and never the host's ssh agent, so nothing in the
// machine gets an agent that could log it in as root. A prefix so that
// ssh NAME<Tab> still completes to the one alias of NAME.
func RootAlias(id, name string) string { return "root." + Alias(id, name) }

// SSHConfig renders the entry: Alias(h.Setup, h.Name), its OpenAlias and, with
// h.RootIdentityFile, its RootAlias.
//
// X11: no entry turns forwarding on; the user asks per session (ssh -X/-Y).
// Every entry says ForwardX11Trusted no, ahead of Debian's and Ubuntu's
// "yes", so -X is untrusted everywhere and only -Y hands the machine the
// host's display (keystrokes, screenshots). OpenAlias and RootAlias also
// say ForwardX11 no, ahead of a user's "Host *" yes; ssh -X still wins.
//
// The host key is pinned (audit VM-F3): StrictHostKeyChecking yes with the
// machine's own known_hosts, no global one, no updates, so a local user
// who grabbed the machine's 127.0.0.1 port gets no login, input or agent.
//
// Pinned against a user's "Host *" after the Include (first value wins;
// audit LV-2): ForwardAgent in every block, and ProxyJump none when
// connecting to 127.0.0.1 (a jump host's 127.0.0.1 is another machine).
// Not pinned, the user's choice: forwardings (ClearAllForwardings would
// drop command-line ones too), LocalCommand, SendEnv.
//
// Paths are quoted for ssh with % doubled; Check refuses what cannot be.
func SSHConfig(h SSHHost) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# managed by vmchamp: %s\n", h.Name)
	agent := "no"
	if h.AgentSocket != "" {
		agent = configPath(h.AgentSocket)
	}
	hostBlock(&b, Alias(h.Setup, h.Name), h, agent, "")
	b.WriteString("\n# for editors vmchamp-open starts: never the ssh agent\n")
	// "no" outright, ahead of any "Host *" with ForwardAgent yes in the
	// user's config: the first value ssh finds wins.
	hostBlock(&b, OpenAlias(h.Setup, h.Name), h, "no", "no")
	if h.RootIdentityFile != "" {
		b.WriteString("\n# root in the machine: only with the root key, never the ssh agent\n")
		r := h
		r.User, r.IdentityFile = "root", h.RootIdentityFile
		hostBlock(&b, RootAlias(h.Setup, h.Name), r, "no", "no")
	}
	return b.String()
}

// hostBlock writes one Host block; agent and x11 are ForwardAgent and
// ForwardX11, "" for none.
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
	if agent != "" && agent != "yes" && agent != "no" {
		// ssh forwards only if an agent is there: SSH_AUTH_SOCK, which
		// IdentityAgent sets, else nothing reaches the machine without
		// one on the host. Logins still take only IdentityFile
		// (IdentitiesOnly); the host's own agent is never asked.
		fmt.Fprintf(b, "  IdentityAgent %s\n", agent)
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

// Check refuses paths configPath cannot quote: a control char (a newline
// would add lines), " or \ (ssh's quoting), "${" (ssh expands env vars
// there, unescapably); and a Name or User that is no plain name (they go
// into the entry as they are: a newline would add options of its own).
func (h SSHHost) Check() error {
	if !project.ValidName(h.Name) {
		return fmt.Errorf("the machine name %q: want lower case letters, digits, _ and - (at most 32)", h.Name)
	}
	if h.Setup != "" && (len(h.Setup) != idLen || strings.Trim(h.Setup, "0123456789abcdef") != "") {
		return fmt.Errorf("the setup ID %q: want %d hex digits", h.Setup, idLen)
	}
	if !plainUser.MatchString(h.User) {
		return fmt.Errorf("the machine user %q: want a Linux user name (lower case letters, digits, _ and -, at most 32)", h.User)
	}
	if h.HostKeyAlias == "" || strings.ContainsFunc(h.HostKeyAlias, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '_')
	}) {
		return fmt.Errorf("the host key alias %q: want letters, digits, - . _", h.HostKeyAlias)
	}
	if h.KnownHostsFile == "" {
		return errors.New("no known_hosts file for the host key of the machine")
	}
	// A newline would end the ProxyCommand line and start options of its
	// own (an env var or the executable's path in it).
	if strings.ContainsFunc(h.ProxyCommand, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return fmt.Errorf("the ssh ProxyCommand %q has a control char: ssh's config cannot hold it (a newline in the vmchamp path, an XDG_* dir or the engine's host?)", h.ProxyCommand)
	}
	for _, p := range []string{h.IdentityFile, h.RootIdentityFile, h.KnownHostsFile, h.AgentSocket} {
		bad := strings.ContainsAny(p, "\"\\") || strings.Contains(p, "${")
		for _, r := range p {
			if r < 0x20 || r == 0x7f {
				bad = true
			}
		}
		if bad {
			return fmt.Errorf("the key %q: ssh's config cannot name it (a control char, \", \\ or ${ in its path): move the vmchamp dirs (HOME, XDG_DATA_HOME or VMCHAMP_DIR) to a plainer path", p)
		}
	}
	return nil
}

// plainUser is a Linux user name as config.ValidUser takes it.
var plainUser = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// ProxyCommand is argv as an ssh ProxyCommand: each word quoted for sh,
// which ssh runs it with, and "%" doubled, which ssh would expand.
func ProxyCommand(argv ...string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = strings.ReplaceAll(shq.Word(a), "%", "%%")
	}
	return strings.Join(q, " ")
}

// IncludeLine is what ~/.ssh/config needs (at the top) to pick up the
// default setup's entries; another setup has a line of its own (Setup).
const IncludeLine = "Include ~/.ssh/vmchamp/*.conf"

// HasInclude reports whether config, home's ssh config, already has the
// Include line want (a Setup's).
func HasInclude(home, config, want string) bool {
	is := includeMatch(home, want)
	for _, line := range strings.Split(config, "\n") {
		if is(line) {
			return true
		}
	}
	return false
}

// EnsureInclude puts want (a Setup's Include line) at the top of home's
// ~/.ssh/config (where it applies to every host) unless it is there,
// creating the file if need be, and reports whether it added it.
func EnsureInclude(home, want string) (bool, error) {
	added := false
	err := updateSSHConfig(home, true, func(config string, _ bool) (string, error) {
		added = !HasInclude(home, config, want)
		if !added {
			return config, nil
		}
		return withInclude(config, want), nil
	})
	return added && err == nil, err
}

// errConfigChanged: ~/.ssh/config changed while updateSSHConfig worked on it.
var errConfigChanged = errors.New("~/.ssh/config changed meanwhile")

// removeConfig is what an updateSSHConfig change returns to remove the
// file (vmchamp made it, nothing else is in it).
const removeConfig = "\x00remove"

// updateSSHConfig changes home's ~/.ssh/config to change(content, exists)
// ("" for a missing file; the same content: no write; removeConfig: the
// file goes). One vmchamp at a time (a lock on ~/.ssh, mk: made if
// missing), and again from the start if the file changed meanwhile (the
// user's editor), so no update is lost.
func updateSSHConfig(home string, mk bool, change func(config string, exists bool) (string, error)) error {
	dir := filepath.Join(home, ".ssh")
	if mk {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	l, err := os.Open(dir)
	if errors.Is(err, fs.ErrNotExist) && !mk {
		_, err = change("", false)
		return err
	}
	if err != nil {
		return err
	}
	defer l.Close()
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	path := sshConfigPath(home)
	for range 3 {
		b, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		exists := err == nil
		out, err := change(string(b), exists)
		if err != nil || out == string(b) {
			return err
		}
		if out == removeConfig {
			if !exists {
				return nil
			}
			if cur, err := os.ReadFile(path); err != nil || string(cur) != string(b) {
				continue
			}
			return os.Remove(path)
		}
		err = writeSSHConfigIf(path, out, func() bool {
			cur, err := os.ReadFile(path)
			return (err == nil) == exists && string(cur) == string(b)
		})
		if !errors.Is(err, errConfigChanged) {
			return err
		}
	}
	return errConfigChanged
}

// includeComment is the line EnsureInclude puts above an Include line.
const includeComment = "# vmchamp's machines, for ssh <name>.vmchamp and editors"

// withInclude is config with want (and includeComment) at the top.
func withInclude(config, want string) string {
	head := includeComment + "\n" + want + "\n"
	if len(config) > 0 {
		head += "\n"
	}
	return head + config
}

// writeSSHConfigIf replaces the ssh config at path with content if
// same() still holds right before (else errConfigChanged): a copy is
// written beside it, synced, and renamed over it, so a failure or a
// crash never leaves it half written or empty, and a symlinked config
// (dotfiles) stays a link, its target replaced, with the target's
// permissions.
func writeSSHConfigIf(path, content string, same func() bool) error {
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
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && !same() {
		err = errConfigChanged
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err == nil {
		if d, derr := os.Open(filepath.Dir(path)); derr == nil {
			d.Sync()
			d.Close()
		}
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

// EnsureRootKey returns the root key pair in dir (project.KeysDir), one
// for all machines (RootAlias). Not in ~/.ssh, where ssh-add or a key
// manager might load it into an agent forwarded into a machine.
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

// makeKey runs ssh-keygen for priv unless it is there. A lock serializes
// two first starts: ssh-keygen finding the other's key would ask to
// overwrite it and fail without a terminal. A private key without its
// .pub is left alone (check says how to make the .pub).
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
