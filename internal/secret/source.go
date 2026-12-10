package secret

// Where a secret comes from, besides a host file (path.go): the desktop's
// keyring over the Secret Service (keyring_linux.go), rbw, or a command
// of the user's. Each is read only after the user's yes (or under a
// grant), never cached; Check before the question touches no secret and
// never makes a manager ask to unlock.
//
// What guards the host here: the machine names only a NAME; the
// reference or command comes from the list, which the machine cannot
// write. Programs run without a shell, from an absolute path outside
// anything a machine can write, with a whitelisted environment whose
// paths are outside it too, in /. Their stderr goes only into the
// bridge's log (cut, without the value); a machine learns only that the
// host could not read it (HostError).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// The kinds of source.
const (
	KindFile    = "file"
	KindKeyring = "keyring"
	KindRbw     = "rbw"
	KindCmd     = "cmd"
)

// The prefixes of a reference (Entry.From).
const (
	PrefixKeyring = "keyring:"
	PrefixRbw     = "rbw:"
)

// MaxArgs is the most words a command has; MaxAttrs the most attributes
// a keyring reference matches.
const MaxArgs, MaxAttrs = 64, 16

// ReadWait bounds reading from a manager or a command, its unlock prompt
// included: time to type a master password.
const ReadWait = 90 * time.Second

// readWait is ReadWait, shorter in tests.
var readWait = ReadWait

// Kind is where e comes from: KindFile, KindKeyring, KindRbw or KindCmd.
func (e Entry) Kind() string {
	switch {
	case e.Cmd != nil:
		return KindCmd
	case strings.HasPrefix(e.From, PrefixKeyring):
		return KindKeyring
	case strings.HasPrefix(e.From, PrefixRbw):
		return KindRbw
	}
	return KindFile
}

// Source is where e comes from as the user wrote it: the path, the
// reference, or the command as shell words.
func (e Entry) Source() string {
	switch e.Kind() {
	case KindFile:
		return e.Path
	case KindCmd:
		return Words(e.Cmd)
	}
	return e.From
}

// Words is argv as shell words, for the user to read.
func Words(argv []string) string {
	ws := make([]string, len(argv))
	for i, a := range argv {
		ws[i] = shq.Word(a)
		if rest, ok := strings.CutPrefix(a, "~/"); ok && i == 0 && shq.Word(rest) == rest {
			ws[i] = a // the program, under the home (Check expands it)
		}
	}
	return strings.Join(ws, " ")
}

// HostError is an error whose text is for the host alone (the bridge's
// log, vmchamp on the host): it may name vaults, accounts or a manager's
// own words. A machine gets MachineText.
type HostError struct{ Err error }

func (e *HostError) Error() string { return e.Err.Error() }
func (e *HostError) Unwrap() error { return e.Err }

// MachineText is what a machine learns of a HostError.
const MachineText = "the host could not read it (the bridge log there says why)"

func hostErr(f string, a ...any) error { return &HostError{fmt.Errorf(f, a...)} }

// plainText checks s: UTF-8, no control characters, at most MaxPath
// bytes; what says what for errors.
func plainText(what, s string) error {
	switch {
	case len(s) > MaxPath:
		return fmt.Errorf("%s is longer than %d bytes", what, MaxPath)
	case !utf8.ValidString(s):
		return fmt.Errorf("%s is not UTF-8", what)
	case strings.IndexFunc(s, unicode.IsControl) >= 0:
		return fmt.Errorf("%s has a control character", what)
	}
	return nil
}

// CheckFrom accepts a reference: keyring:ATTR=VALUE[,ATTR=VALUE…] or
// rbw:NAME[#FIELD].
func CheckFrom(f string) error {
	if err := plainText("the reference", f); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(f, PrefixKeyring):
		_, err := ParseKeyring(f)
		return err
	case strings.HasPrefix(f, PrefixRbw):
		_, _, err := ParseRbw(f)
		return err
	}
	return fmt.Errorf("%s: a reference starts with %s or %s", f, PrefixKeyring, PrefixRbw)
}

// ParseKeyring is the attributes of a keyring reference
// "keyring:ATTR=VALUE,ATTR=VALUE": a backslash takes the next character
// as it is (\, and \\ in a value). An item matches if it has all of them.
func ParseKeyring(f string) (map[string]string, error) {
	s, ok := strings.CutPrefix(f, PrefixKeyring)
	if !ok {
		return nil, fmt.Errorf("%s: not a keyring reference", f)
	}
	attrs := map[string]string{}
	var key, val strings.Builder
	inVal := false
	end := func() error {
		k, v := key.String(), val.String()
		switch {
		case !inVal || k == "":
			return fmt.Errorf("%s: give ATTR=VALUE pairs, split by commas (keyring:Title=npm token)", f)
		case strings.Trim(k, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789:._-") != "":
			return fmt.Errorf("%s: an attribute name is of a-z, A-Z, 0-9, ':', '.', '_' and '-'", f)
		case v == "":
			return fmt.Errorf("%s: %s has no value", f, k)
		}
		if _, dup := attrs[k]; dup {
			return fmt.Errorf("%s: %s twice", f, k)
		}
		attrs[k] = v
		key.Reset()
		val.Reset()
		inVal = false
		return nil
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\':
			if i++; i == len(rs) {
				return nil, fmt.Errorf("%s: a backslash at the end", f)
			}
			c = rs[i]
		case c == ',':
			if err := end(); err != nil {
				return nil, err
			}
			continue
		case c == '=' && !inVal:
			inVal = true
			continue
		}
		if inVal {
			val.WriteRune(c)
		} else {
			key.WriteRune(c)
		}
	}
	if err := end(); err != nil {
		return nil, err
	}
	if len(attrs) > MaxAttrs {
		return nil, fmt.Errorf("%s: at most %d attributes", f, MaxAttrs)
	}
	return attrs, nil
}

// KeyringRef is the reference to attrs, ParseKeyring's inverse.
func KeyringRef(attrs map[string]string) string {
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	esc := strings.NewReplacer(`\`, `\\`, `,`, `\,`)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + esc.Replace(attrs[k])
	}
	return PrefixKeyring + strings.Join(parts, ",")
}

// ParseRbw is the entry name and field (none: the password) of
// "rbw:NAME[#FIELD]"; the last # splits them.
func ParseRbw(f string) (name, field string, err error) {
	s, ok := strings.CutPrefix(f, PrefixRbw)
	if !ok {
		return "", "", fmt.Errorf("%s: not an rbw reference", f)
	}
	name = s
	if i := strings.LastIndexByte(s, '#'); i >= 0 {
		name, field = s[:i], s[i+1:]
		if field == "" {
			return "", "", fmt.Errorf("%s: no field after #", f)
		}
	}
	switch {
	case name == "":
		return "", "", fmt.Errorf("%s: no entry name (rbw:NAME or rbw:NAME#FIELD)", f)
	case strings.HasPrefix(name, "-"), strings.HasPrefix(field, "-"):
		// Never an option of rbw's.
		return "", "", fmt.Errorf("%s: a name or field must not start with -", f)
	}
	return name, field, nil
}

// CheckCmd accepts a command: 1 to MaxArgs words of plain text, the
// first the program, absolute or under ~.
func CheckCmd(argv []string) error {
	switch {
	case len(argv) == 0:
		return errors.New("the command is empty")
	case len(argv) > MaxArgs:
		return fmt.Errorf("the command has more than %d words", MaxArgs)
	}
	for _, a := range argv {
		if err := plainText("the command", a); err != nil {
			return err
		}
	}
	if err := CheckPathText(argv[0]); err != nil {
		return fmt.Errorf("the program %q: %w (no lookup in PATH: a machine could put a program of the same name first)", argv[0], err)
	}
	return nil
}

// Check checks that e can be read, before the user is asked: a file as
// checkFile does; a program (rbw, the command's) as program does; a
// keyring reference only as text: the keyring is not touched before the
// yes (a search can be slow, start the keyring, or, set so, ask to
// unlock; Probe searches, for vmchamp secret add). Its errors for other
// kinds than a file are HostErrors: the machine never learns where a
// secret comes from.
func (r Rules) Check(e Entry) (Checked, error) {
	c, err := r.check(e)
	return c, hostOnly(e, err)
}

// Probe is Check, and for a keyring entry a search (never an unlock):
// for the user, when they add it.
func (r Rules) Probe(e Entry) error {
	if _, err := r.Check(e); err != nil || e.Kind() != KindKeyring {
		return err
	}
	attrs, _ := ParseKeyring(e.From)
	return r.keyringCheck(attrs)
}

// hostOnly is err as a HostError where e is not a file.
func hostOnly(e Entry, err error) error {
	if err == nil || e.Kind() == KindFile {
		return err
	}
	if _, ok := errors.AsType[*HostError](err); ok {
		return err
	}
	return &HostError{err}
}

func (r Rules) check(e Entry) (Checked, error) {
	switch e.Kind() {
	case KindFile:
		return r.checkFile(e)
	case KindCmd:
		p, err := Expand(e.Cmd[0], r.Home)
		if err != nil {
			return Checked{}, err
		}
		prog, err := r.program(p)
		if err != nil {
			return Checked{}, err
		}
		return Checked{Prog: prog, From: "your command " + Words(append([]string{prog}, e.Cmd[1:]...))}, nil
	case KindRbw:
		name, field, err := ParseRbw(e.From)
		if err != nil {
			return Checked{}, err
		}
		prog, err := r.lookPath("rbw")
		if err != nil {
			return Checked{}, err
		}
		from := "rbw " + name
		if field != "" {
			from += ", field " + field
		}
		return Checked{Prog: prog, From: from}, nil
	case KindKeyring:
		if _, err := ParseKeyring(e.From); err != nil {
			return Checked{}, err
		}
		return Checked{From: "keyring " + strings.TrimPrefix(e.From, PrefixKeyring)}, nil
	}
	return Checked{}, fmt.Errorf("%s: unknown kind", e.Name)
}

// Read reads e after the yes: a file must still be the one Check found
// (want); a program must still be want's; the keyring may ask to unlock,
// rbw's agent too. At most MaxSecret bytes, never empty.
func (r Rules) Read(ctx context.Context, e Entry, want Checked) ([]byte, error) {
	b, err := r.read(ctx, e, want)
	return b, hostOnly(e, err)
}

func (r Rules) read(ctx context.Context, e Entry, want Checked) ([]byte, error) {
	switch e.Kind() {
	case KindFile:
		return r.readFile(e, want)
	case KindKeyring:
		attrs, err := ParseKeyring(e.From)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, readWait)
		defer cancel()
		return r.keyringRead(ctx, attrs)
	}
	c, err := r.Check(e)
	if err != nil {
		return nil, err
	}
	if c.Prog != want.Prog {
		return nil, fmt.Errorf("%s changed while asking (now %s): refused, ask again", want.Prog, c.Prog)
	}
	env, err := r.env()
	if err != nil {
		return nil, err
	}
	if e.Kind() == KindCmd {
		env = append(append(env, r.Extra...), "VMCHAMP_SECRET="+e.Name)
		return r.run(ctx, append([]string{c.Prog}, e.Cmd[1:]...), env, false)
	}
	name, field, _ := ParseRbw(e.From)
	argv := []string{c.Prog, "get"}
	if field != "" {
		argv = append(argv, "--field", field)
	}
	return r.run(ctx, append(argv, "--", name), env, true)
}

// writable tells whether p is in a dir a machine can write (r.Forbidden;
// not the system's).
func (r Rules) writable(p string) (string, bool) {
	for _, d := range r.roots() {
		if within(p, d) {
			return d, true
		}
	}
	return "", false
}

// program checks the program at the absolute path p and is it
// resolved: no dir a machine can write on the way (Resolve), a regular
// executable file of the user's or root's, and neither it nor its dir
// writable by group or others.
func (r Rules) program(p string) (string, error) {
	real, err := r.Resolve(p)
	if err != nil {
		return "", err
	}
	var st unix.Stat_t
	if err := unix.Stat(real, &st); err != nil {
		return "", &os.PathError{Op: "stat", Path: real, Err: err}
	}
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return "", fmt.Errorf("%s is not a regular file", real)
	case st.Mode&0o111 == 0:
		return "", fmt.Errorf("%s is not executable", real)
	case int(st.Uid) != r.UID && st.Uid != 0:
		return "", fmt.Errorf("%s belongs to uid %d: only programs of yours or root's run", real, st.Uid)
	case st.Mode&0o022 != 0:
		return "", fmt.Errorf("%s is writable by group or others (mode %04o): refused", real, st.Mode&0o7777)
	}
	dir := filepath.Dir(real)
	if err := unix.Stat(dir, &st); err != nil {
		return "", &os.PathError{Op: "stat", Path: dir, Err: err}
	}
	switch {
	case int(st.Uid) != r.UID && st.Uid != 0:
		return "", fmt.Errorf("%s: its dir %s belongs to uid %d: refused", real, dir, st.Uid)
	case st.Mode&0o022 != 0:
		return "", fmt.Errorf("%s: its dir %s is writable by group or others: refused", real, dir)
	}
	return real, nil
}

// lookPath finds name in PATH as program checks it: only absolute dirs
// that no machine can write. The first that passes wins.
func (r Rules) lookPath(name string) (string, error) {
	var refused error
	for _, d := range filepath.SplitList(r.getenv("PATH")) {
		if !filepath.IsAbs(d) {
			continue
		}
		if _, w := r.writable(filepath.Clean(d)); w {
			continue
		}
		p := filepath.Join(d, name)
		if _, err := os.Stat(p); err != nil {
			continue
		}
		prog, err := r.program(p)
		if err == nil {
			return prog, nil
		}
		if refused == nil {
			refused = err
		}
	}
	if refused != nil {
		return "", refused
	}
	return "", fmt.Errorf("%s: %w (not found in PATH)", name, ErrNotInstalled)
}

// ErrNotInstalled: a manager's program is not in PATH.
var ErrNotInstalled = errors.New("not installed")

// environ is r.Environ, or os.Environ.
func (r Rules) environ() []string {
	if r.Environ != nil {
		return r.Environ()
	}
	return os.Environ()
}

// getenv is k's value in environ, the last if twice.
func (r Rules) getenv(k string) string {
	v := ""
	for _, kv := range r.environ() {
		if name, val, ok := strings.Cut(kv, "="); ok && name == k {
			v = val
		}
	}
	return v
}

// envKeep are the variables a program gets from vmchamp's environment
// (with envKeepPrefix): what managers need to find their stores, agents
// and the desktop. Nothing else: the shell vmchamp start ran in may have
// taken variables from a project (direnv), which a machine can write.
var envKeep = []string{
	"HOME", "USER", "LOGNAME", "LANG", "LANGUAGE", "TZ",
	"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME",
	"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "SSH_AUTH_SOCK",
	"GNUPGHOME", "PASSWORD_STORE_DIR", "RBW_PROFILE", "SOPS_AGE_KEY_FILE",
	"VAULT_ADDR", "VAULT_TOKEN", "VAULT_NAMESPACE", "VAULT_CACERT", "BW_SESSION",
}

var envKeepPrefix = []string{"LC_", "OP_"}

// env is the environment of a program: envKeep's variables, PATH
// without relative dirs and dirs a machine can write. A variable that
// holds a path a machine can write is an error: GNUPGHOME there could
// bring a gpg-agent.conf that runs a program of the machine's.
func (r Rules) env() ([]string, error) {
	kept := map[string]string{}
	for _, kv := range r.environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || v == "" || !slices.Contains(envKeep, k) && !slices.ContainsFunc(envKeepPrefix, func(p string) bool { return strings.HasPrefix(k, p) }) {
			continue
		}
		kept[k] = v
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(kept)) {
		v := kept[k]
		for _, p := range envPaths(v) {
			if d, w := r.writable(filepath.Clean(p)); w {
				// Never the value: it may be a token.
				return nil, fmt.Errorf("%s names a path in %s, which a machine can write: refused (start the machine from a shell without it)", k, d)
			}
		}
		out = append(out, k+"="+v)
	}
	var path []string
	for _, d := range filepath.SplitList(r.getenv("PATH")) {
		if !filepath.IsAbs(d) {
			continue
		}
		if _, w := r.writable(filepath.Clean(d)); !w {
			path = append(path, d)
		}
	}
	if len(path) == 0 {
		path = []string{"/usr/local/bin", "/usr/bin", "/bin"}
	}
	return append(out, "PATH="+strings.Join(path, string(filepath.ListSeparator))), nil
}

// envPaths are the absolute paths in an environment value: the parts of
// a list (a:b), and the paths of a D-Bus address
// (unix:path=/x,guid=…;unix:dir=/y).
func envPaths(v string) []string {
	var out []string
	for _, p := range filepath.SplitList(v) {
		if filepath.IsAbs(p) {
			out = append(out, p)
		}
	}
	for _, a := range strings.Split(v, ";") {
		_, kvs, ok := strings.Cut(a, ":")
		if !ok {
			continue
		}
		for _, kv := range strings.Split(kvs, ",") {
			k, p, _ := strings.Cut(kv, "=")
			if (k == "path" || k == "dir" || k == "tmpdir") && filepath.IsAbs(p) {
				if u, err := url.PathUnescape(p); err == nil {
					p = u
				}
				out = append(out, p)
			}
		}
	}
	return out
}

// capped keeps the first max bytes written to it and counts the rest.
type capped struct {
	b    []byte
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - len(c.b); room < len(p) {
		c.over = true
		c.b = append(c.b, p[:max(room, 0)]...)
	} else {
		c.b = append(c.b, p...)
	}
	return len(p), nil
}

// run runs argv with env in /, no stdin, within readWait, and is its
// stdout (one trailing newline cut if trim). A failure is a HostError
// with the program's first stderr line, the value cut out of it.
func (r Rules) run(ctx context.Context, argv, env []string, trim bool) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, readWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env, cmd.Dir = env, "/"
	out := &capped{max: MaxSecret}
	errb := &capped{max: 4 << 10}
	cmd.Stdout, cmd.Stderr = out, errb
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	prog := filepath.Base(argv[0])
	if out.over {
		clear(out.b)
		return nil, hostErr("%s gave more than %d KiB: refused", prog, MaxSecret>>10)
	}
	if err != nil {
		why := err.Error()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			why = fmt.Sprintf("took longer than %s (an unlock prompt nobody answered?)", readWait)
		}
		if l := StderrLine(errb.b, out.b); l != "" {
			why += ": " + l
		}
		clear(out.b)
		return nil, hostErr("%s failed: %s", prog, why)
	}
	b := out.b
	if trim {
		b = bytes.TrimSuffix(b, []byte("\n"))
	}
	if len(b) == 0 {
		return nil, hostErr("%s gave nothing", prog)
	}
	return b, nil
}

// StderrLine is the first non-empty line of stderr for a log: without
// control characters, at most 300 bytes, and with every occurrence of
// value (and of each of its lines of 4 bytes or more) cut out, so a
// program that prints the secret on stderr too leaks nothing into the
// log.
func StderrLine(stderr, value []byte) string {
	s := string(stderr)
	cut := func(v string) {
		if v != "" {
			s = strings.ReplaceAll(s, v, "[cut]")
		}
	}
	cut(string(value))
	for _, l := range strings.Split(string(value), "\n") {
		if l = strings.TrimSuffix(l, "\r"); len(l) >= 4 {
			cut(l)
		}
	}
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || r == utf8.RuneError {
				return -1
			}
			return r
		}, l))
		if l == "" {
			continue
		}
		if len(l) > 300 {
			l = strings.ToValidUTF8(l[:300], "") + "…"
		}
		return l
	}
	return ""
}
