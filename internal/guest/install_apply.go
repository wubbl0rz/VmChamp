package guest

// What Install does as root: each step checks first and changes only
// what is missing, says what it did in a line (a step with nothing to
// do says nothing), and passes the commands' output through as they
// run, writing it to LogFile too.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// LogFile has the output of the last run's commands.
const LogFile = InstallDir + "/last.log"

// aptFresh is how old apt's lists may be before an install updates
// them first.
const aptFresh = 24 * time.Hour

// runner runs the commands of a run, logging their output; a var for
// tests (run and query).
type runner struct {
	out    io.Writer
	log    io.Writer
	dry    bool
	logBuf *bytes.Buffer // the last command's output (systemctlWhy)
	steps  int           // the steps said
}

// homeEnv is what apply adds to the environment of every command it
// runs (privateHome).
var homeEnv []string

// cmdEnv is the environment of a command run with env added: ours,
// homeEnv, env (of a name twice, the later one counts).
func cmdEnv(env ...string) []string {
	return append(append(os.Environ(), homeEnv...), env...)
}

// privateHome makes a new dir for the commands apply runs to have as
// HOME, with GNUPGHOME in it, and sets homeEnv to them until done
// removes it: what they keep there (gpg's keyring, caches, a feature
// script's dotfiles) must go neither into the user's home, the host's
// mounted, nor into root's (a layer's install must not write under
// /home or /root).
func privateHome() (done func(), err error) {
	dir, err := os.MkdirTemp("", "vmchamp-features-home.")
	if err != nil {
		return nil, err
	}
	gh := filepath.Join(dir, "gnupg")
	if err := os.Mkdir(gh, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	homeEnv = []string{"HOME=" + dir, "GNUPGHOME=" + gh}
	return func() {
		homeEnv = nil
		_ = os.RemoveAll(dir)
	}, nil
}

// runCmd runs argv with env added, its output to w; a var for tests.
var runCmd = func(w io.Writer, env []string, argv ...string) error {
	c := exec.Command(argv[0], argv[1:]...)
	c.Env = cmdEnv(env...)
	c.Stdin = nil
	c.Stdout, c.Stderr = w, w
	if argv[0] == "dnf" || argv[0] == "rpm" {
		// rpm's scriptlets may close every possible fd, which takes long
		// with a huge nofile limit.
		lim := unix.Rlimit{Cur: 1024, Max: 1024}
		var old unix.Rlimit
		if unix.Getrlimit(unix.RLIMIT_NOFILE, &old) == nil && old.Max > 1024 {
			_ = unix.Setrlimit(unix.RLIMIT_NOFILE, &lim)
			defer func() { _ = unix.Setrlimit(unix.RLIMIT_NOFILE, &old) }()
		}
	}
	return c.Run()
}

// queryCmd runs a command that only reads, for its output; a var for
// tests.
var queryCmd = func(argv ...string) ([]byte, error) {
	c := exec.Command(argv[0], argv[1:]...)
	c.Env = cmdEnv("LC_ALL=C")
	return c.Output()
}

// step says what a step does (or would, in a dry run).
func (r *runner) step(format string, a ...any) {
	r.steps++
	if r.dry {
		format = "would " + format
	}
	fmt.Fprintf(r.out, "  "+format+"\n", a...)
}

// run runs argv as a step's command, its output passed through to the
// user as it comes (and to the log); a failure's error names the
// command and its exit status (its output was shown already).
func (r *runner) run(env []string, argv ...string) error {
	fmt.Fprintf(r.log, "$ %s\n", strings.Join(argv, " "))
	r.logBuf.Reset()
	err := runCmd(io.MultiWriter(r.out, r.log, r.logBuf), env, argv...)
	if err != nil {
		return fmt.Errorf("%s failed (%v)", strings.Join(argv, " "), err)
	}
	return nil
}

// apply carries p out (o.DryRun: only says what it would do).
func apply(out io.Writer, p *Plan, o InstallOptions) (err error) {
	start := time.Now()
	t := p.Target
	r := &runner{out: out, log: io.Discard, dry: o.DryRun, logBuf: &bytes.Buffer{}}
	fmt.Fprintf(out, "features: %s on %s\n", featureNames(p.Features), t)
	done, err := privateHome()
	if err != nil {
		return err
	}
	defer done()
	if !o.DryRun {
		dir := path(InstallDir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return err
		}
		defer lock.Close()
		if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
			fmt.Fprintln(out, "  waiting for another install to end")
			if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
				return err
			}
		}
		lf, err := os.Create(path(LogFile))
		if err != nil {
			return err
		}
		defer lf.Close()
		r.log = lf
		defer func() {
			if err != nil {
				err = fmt.Errorf("%w\n(the whole output is in %s)", err, LogFile)
				if hs := p.Hosts(); len(hs) > 0 && t.Network == "filtered" {
					err = fmt.Errorf("%w\nnetwork mode filtered: the network rules must allow %s (on the host: vmchamp filter)", err, strings.Join(hs, " "))
				}
			}
		}()
	}
	who := o.User
	if who == "root" {
		who = ""
	}
	// VMCHAMP_KIND: the layer build's --kind, else what the machine
	// recorded.
	kind := o.Kind
	if kind == "" {
		kind = readKV(path(InfoFile))[InfoKind]
	}

	pm := pmFor(t)
	var missing []string
	if len(p.Packages) > 0 {
		missing = pm.missing(p.Packages)
	}
	refresh := false
	for _, rp := range p.Repos {
		if !repoNeeded(p, rp.Name, missing) {
			continue
		}
		changed, err := ensureRepo(r, t, rp)
		if err != nil {
			return fmt.Errorf("repository %s: %w", rp.Name, err)
		}
		refresh = refresh || changed
	}
	for _, e := range p.Enable {
		changed, err := enableRepo(r, e)
		if err != nil {
			return fmt.Errorf("enable repository %s: %w", e, err)
		}
		refresh = refresh || changed
	}
	if len(missing) > 0 {
		if err := pm.install(r, missing, refresh); err != nil {
			return err
		}
		if !o.DryRun {
			if still := pm.missing(missing); len(still) > 0 {
				return fmt.Errorf("%s ended, but these are not installed: %s", pm.name, strings.Join(still, " "))
			}
		}
	}
	for _, g := range p.Groups {
		if err := ensureGroup(r, g, who); err != nil {
			return fmt.Errorf("group %s: %w", g, err)
		}
	}
	// A service that does not start is a warning: the packages are
	// there, and a later run tries it again. One that failed is tried
	// once more after the scripts ran: a feature's script may make it
	// startable (docker's daemon.json on a kernel without xt_addrtype).
	failed := map[string]string{}
	for _, s := range p.Services {
		if why := ensureService(r, t, s); why != "" {
			failed[s] = why
		}
	}
	a := readApplied()
	scripts := 0
	for _, n := range p.Scripts {
		if ap, ok := a.Features[n]; ok && ap.Hash == featureByName(p, n).Hash {
			continue // ran with this manifest already
		}
		r.step("run the script of %s", n)
		if o.DryRun {
			continue
		}
		env := append([]string{"VMCHAMP_FEATURE=" + n}, ScriptEnv(FamilyOfID(t.ID, t.IDLike), kind, who, t.ID, t.VersionID)...)
		if err := r.run(env, "/bin/sh", "-euc", p.scripts[n]); err != nil {
			return fmt.Errorf("the script of %s: %w", n, err)
		}
		scripts++
	}
	var warnings []string
	for _, s := range p.Services {
		why, ok := failed[s]
		if !ok {
			continue
		}
		if scripts > 0 && t.Systemd {
			// Its start limit may be hit (dockerd's Restart=always).
			_ = r.run(nil, "systemctl", "reset-failed", s)
			why = ensureService(r, t, s)
		}
		if why != "" {
			warnings = append(warnings, fmt.Sprintf("%s installed; the service %s did not start: %s", serviceOwner(p, s), s, why))
		}
	}
	if r.steps == 0 {
		fmt.Fprintln(out, "  nothing to do: all there already")
	}
	if o.DryRun {
		return nil
	}
	a.Engine, a.Distro = EngineVersion, t.String()
	for _, f := range p.Features {
		a.Features[f.Name] = AppliedFeature{
			Hash: f.Hash, Source: p.Sources[f.Name], Packages: p.pkgs[f.Name], Repos: p.repos[f.Name],
		}
	}
	if b, err := json.MarshalIndent(a, "", "  "); err == nil {
		_ = writeIfChanged(path(AppliedFile), append(b, '\n'), 0o644)
	}
	fmt.Fprintf(out, "features: done in %s\n", time.Since(start).Round(100*time.Millisecond))
	for _, w := range warnings {
		fmt.Fprintf(out, "features: warning: %s\n", w)
	}
	return nil
}

// repoNeeded says whether repository name is needed: a feature of p
// that has it misses one of its packages (missing), or has none. A
// feature whose packages are all there needs no repository: they may
// have come from another one for the same packages (the base's mise,
// from extrepo's source for mise.jdx.dev, which apt refuses next to a
// second one with another key).
func repoNeeded(p *Plan, name string, missing []string) bool {
	for _, f := range p.Features {
		if !slices.Contains(p.repos[f.Name], name) {
			continue
		}
		pkgs := p.pkgs[f.Name]
		if len(pkgs) == 0 || slices.ContainsFunc(pkgs, func(x string) bool { return slices.Contains(missing, x) }) {
			return true
		}
	}
	return false
}

// serviceOwner is the name of the feature of p that has service s.
func serviceOwner(p *Plan, s string) string {
	for _, f := range p.Features {
		if slices.Contains(f.Services, s) {
			return f.Name
		}
	}
	return s
}

func featureByName(p *Plan, n string) *Feature {
	for _, f := range p.Features {
		if f.Name == n {
			return f
		}
	}
	return &Feature{}
}

func featureNames(fs []*Feature) string {
	var n []string
	for _, f := range fs {
		n = append(n, f.Name)
	}
	return strings.Join(n, " ")
}

// pm is a package manager.
type pm struct {
	name    string
	missing func(pkgs []string) []string
	install func(r *runner, pkgs []string, refresh bool) error
}

func pmFor(t Target) pm {
	switch t.PM {
	case "apt":
		return pm{"apt-get", aptMissing, aptInstall}
	case "dnf":
		return pm{"dnf", dnfMissing, dnfInstall}
	case "pacman":
		return pm{"pacman", pacmanMissing, pacmanInstall}
	}
	return pm{"none", func(p []string) []string { return p }, func(*runner, []string, bool) error {
		return errors.New("no package manager known here")
	}}
}

// aptMissing are those of pkgs dpkg has not installed.
func aptMissing(pkgs []string) []string {
	b, _ := queryCmd(append([]string{"dpkg-query", "-W", "-f=${db:Status-Abbrev} ${Package}\\n"}, pkgs...)...)
	ok := map[string]bool{}
	for l := range strings.SplitSeq(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) == 2 && f[0] == "ii" {
			ok[f[1]] = true
		}
	}
	var m []string
	for _, p := range pkgs {
		// dpkg-query names a multi-arch package with its arch.
		name, _, _ := strings.Cut(p, ":")
		if !ok[name] && !ok[p] {
			m = append(m, p)
		}
	}
	return m
}

var aptEnv = []string{"DEBIAN_FRONTEND=noninteractive"}

// aptListsStale says whether apt's lists are missing (the base has
// none) or older than aptFresh.
func aptListsStale() bool {
	ents, err := os.ReadDir(path("/var/lib/apt/lists"))
	if err != nil {
		return true
	}
	var newest time.Time
	has := false
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), "_Packages") && !strings.HasSuffix(e.Name(), "_Packages.lz4") {
			continue
		}
		has = true
		if fi, err := e.Info(); err == nil && fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	return !has || time.Since(newest) > aptFresh
}

func aptInstall(r *runner, pkgs []string, refresh bool) error {
	if refresh || aptListsStale() {
		r.step("update apt's lists")
		if !r.dry {
			if err := r.run(aptEnv, "apt-get", "update"); err != nil {
				return err
			}
		}
	}
	r.step("install %s", strings.Join(pkgs, " "))
	if r.dry {
		return nil
	}
	return r.run(aptEnv, append([]string{"apt-get", "install", "-y", "--no-install-recommends"}, pkgs...)...)
}

// dnfMissing are those of pkgs nothing installed provides (rpm), and
// groups (@id) dnf has not installed.
func dnfMissing(pkgs []string) []string {
	var m, plain, groups []string
	for _, p := range pkgs {
		if g, ok := strings.CutPrefix(p, "@"); ok {
			groups = append(groups, g)
		} else {
			plain = append(plain, p)
		}
	}
	for _, p := range plain {
		if _, err := queryCmd("rpm", "-q", "--whatprovides", p); err != nil {
			m = append(m, p)
		}
	}
	if len(groups) > 0 {
		have := dnfGroupsInstalled()
		for _, g := range groups {
			if !have[g] {
				m = append(m, "@"+g)
			}
		}
	}
	return m
}

// dnf5 says whether dnf is dnf5 (Fedora 41 and later): its groups are
// listed otherwise than dnf4's (the EL distros).
func dnf5() bool {
	l, err := os.Readlink(path("/usr/bin/dnf"))
	return (err == nil && strings.Contains(l, "dnf5")) || exists("/usr/bin/dnf5")
}

// dnfGroupsInstalled are the ids of the dnf groups installed.
func dnfGroupsInstalled() map[string]bool {
	have := map[string]bool{}
	if dnf5() {
		// "ID  Name  Installed" rows.
		b, _ := queryCmd("dnf", "-q", "group", "list", "--installed")
		for l := range strings.SplitSeq(string(b), "\n") {
			if f := strings.Fields(l); len(f) > 0 && f[0] != "ID" {
				have[f[0]] = true
			}
		}
		return have
	}
	// dnf4: "   Name (id)" rows under "Installed Groups:" (and
	// "Installed Environment Groups:"); it takes --ids only without
	// --installed.
	b, _ := queryCmd("dnf", "-q", "group", "list", "--ids")
	installed := false
	for l := range strings.SplitSeq(string(b), "\n") {
		if !strings.HasPrefix(l, " ") {
			installed = strings.HasPrefix(l, "Installed ")
			continue
		}
		l = strings.TrimSpace(l)
		if i := strings.LastIndexByte(l, '('); installed && i >= 0 && strings.HasSuffix(l, ")") {
			have[l[i+1:len(l)-1]] = true
		}
	}
	return have
}

func dnfInstall(r *runner, pkgs []string, refresh bool) error {
	r.step("install %s", strings.Join(pkgs, " "))
	if r.dry {
		return nil
	}
	// dnf refreshes its metadata itself when it is older than its
	// metadata_expire; a new repository has none yet. Groups take the
	// same @id in dnf4 and dnf5.
	argv := []string{"dnf", "install", "-y", "--setopt=install_weak_deps=False"}
	if refresh {
		argv = append(argv, "--refresh")
	}
	return r.run(nil, append(argv, pkgs...)...)
}

// pacmanMissing are those of pkgs no installed package satisfies
// (pacman -T, provides included).
func pacmanMissing(pkgs []string) []string {
	b, err := queryCmd(append([]string{"pacman", "-T"}, pkgs...)...)
	if err == nil {
		return nil
	}
	var m []string
	for l := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			m = append(m, l)
		}
	}
	if len(m) == 0 { // an error without a list: take it as all missing
		return pkgs
	}
	return m
}

// pacmanInstall installs pkgs with a full upgrade (-Syu): Arch does not
// support partial upgrades. -S on the old sync database may ask for
// versions the mirrors no longer have; -Sy then -S may install a package
// built against newer libraries than those installed. The vm's kernel
// package is held (IgnorePkg), so the upgrade does not replace the
// running kernel's modules.
func pacmanInstall(r *runner, pkgs []string, _ bool) error {
	r.step("install %s (with pacman -Syu: Arch upgrades as a whole)", strings.Join(pkgs, " "))
	if r.dry {
		return nil
	}
	return r.run(nil, append([]string{"pacman", "-Syu", "--needed", "--noconfirm"}, pkgs...)...)
}

// lookupGroup is group g's gid, ok false if there is none; a var for
// tests (they must not read the real /etc/group).
var lookupGroup = func(g string) (gid string, ok bool) {
	grp, err := user.LookupGroup(g)
	if err != nil {
		return "", false
	}
	return grp.Gid, true
}

// inGroup says whether user name is in the group of gid ("": a group
// just added, which nobody is in yet); an error if there is no such
// user. A var for tests.
var inGroup = func(name, gid string) (bool, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return false, err
	}
	if gid == "" {
		return false, nil
	}
	ids, err := u.GroupIds()
	return err == nil && slices.Contains(ids, gid), nil
}

// ensureGroup makes group g (a system group) if there is none, and puts
// user into it ("": nobody).
func ensureGroup(r *runner, g, userName string) error {
	gid, ok := lookupGroup(g)
	if !ok {
		r.step("add group %s", g)
		if !r.dry {
			if err := r.run(nil, "groupadd", "-r", g); err != nil {
				return err
			}
		}
	}
	if userName == "" {
		return nil
	}
	in, err := inGroup(userName, gid)
	if err != nil || in {
		return err
	}
	r.step("add %s to group %s (from the next login on: a new ssh session, or newgrp %s)", userName, g, g)
	if r.dry {
		return nil
	}
	return r.run(nil, "usermod", "-aG", g, userName)
}

// ensureService enables and starts unit s; if it cannot (systemd does
// not run, or systemctl fails), it says why in a line.
func ensureService(r *runner, t Target, s string) string {
	if !t.Systemd {
		return "systemd does not run here"
	}
	_, errE := queryCmd("systemctl", "is-enabled", "--quiet", s)
	_, errA := queryCmd("systemctl", "is-active", "--quiet", s)
	if errE == nil && errA == nil {
		return ""
	}
	r.step("enable and start %s", s)
	if r.dry {
		return ""
	}
	if err := r.run(nil, "systemctl", "enable", "--now", s); err != nil {
		return systemctlWhy(r.logBuf.String(), err)
	}
	return ""
}

// systemctlWhy is the useful line of systemctl's failed output: its
// error ("Job for … failed …", "Failed to …"), not the hints and
// progress around it; else its last other line, else err.
func systemctlWhy(out string, err error) string {
	var last string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "Job for "), strings.HasPrefix(l, "Failed to "):
			return l
		case l == "", strings.HasPrefix(l, "See "), strings.HasPrefix(l, "Synchronizing state"),
			strings.HasPrefix(l, "Executing:"), strings.HasPrefix(l, "Created symlink"):
		default:
			last = l
		}
	}
	if last != "" {
		return last
	}
	return err.Error()
}

// writeIfChanged writes b to f (whole or not at all) unless f has it
// already.
func writeIfChanged(f string, b []byte, mode os.FileMode) error {
	if old, err := os.ReadFile(f); err == nil && bytes.Equal(old, b) {
		return nil
	}
	return fsutil.WriteFile(f, b, mode)
}

// repoFiles are where rp goes on t: the key and the repository.
func repoFiles(t Target, rp Repo) (key, repo string) {
	if t.PM == "apt" {
		return "/etc/apt/keyrings/vmchamp-" + rp.Name + ".asc", "/etc/apt/sources.list.d/vmchamp-" + rp.Name + ".sources"
	}
	return "/etc/pki/rpm-gpg/vmchamp-" + rp.Name + ".asc", "/etc/yum.repos.d/vmchamp-" + rp.Name + ".repo"
}

// repoText is the repository file of rp on t, with its key at keyFile.
func repoText(t Target, rp Repo, keyFile string) (string, error) {
	if t.PM == "apt" {
		suites := rp.Suites
		if suites == "" {
			suites = t.Codename
		}
		if suites == "" {
			return "", errors.New("no suite: os-release has no VERSION_CODENAME, and the feature names none")
		}
		comp := rp.Components
		if comp == "" {
			comp = "main"
		}
		return "# vmchamp (features)\nTypes: deb\nURIs: " + rp.URL + "\nSuites: " + suites + "\nComponents: " + comp + "\nSigned-By: " + keyFile + "\n", nil
	}
	return "# vmchamp (features)\n[" + rp.Name + "]\nname=" + rp.Name + " (vmchamp features)\nbaseurl=" + rp.URL +
		"\nenabled=1\ngpgcheck=1\ngpgkey=file://" + keyFile + "\n", nil
}

// ensureRepo adds rp unless it is there as it should be (its file, its
// key with the pinned fingerprint); it says whether it changed one.
func ensureRepo(r *runner, t Target, rp Repo) (bool, error) {
	keyFile, repoFile := repoFiles(t, rp)
	text, err := repoText(t, rp, keyFile)
	if err != nil {
		return false, err
	}
	if old, err := os.ReadFile(path(repoFile)); err == nil && string(old) == text {
		if k, err := os.ReadFile(path(keyFile)); err == nil {
			if _, err := checkKey(k, rp.Fingerprint); err == nil {
				return false, nil
			}
		}
	}
	r.step("add repository %s (%s, key %s)", rp.Name, rp.URL, rp.Fingerprint)
	if r.dry {
		return true, nil
	}
	key, err := fetchKey(rp.Key)
	if err != nil {
		return false, err
	}
	armored, err := checkKey(key, rp.Fingerprint)
	if err != nil {
		return false, fmt.Errorf("key %s: %w", rp.Key, err)
	}
	if !armored {
		return false, fmt.Errorf("key %s: want an ASCII-armored key", rp.Key)
	}
	fmt.Fprintf(r.log, "key %s: %s, as pinned\n", rp.Key, rp.Fingerprint)
	if err := writeIfChanged(path(keyFile), key, 0o644); err != nil {
		return false, err
	}
	return true, writeIfChanged(path(repoFile), []byte(text), 0o644)
}

// fetchKey downloads a repository's key (at most 1 MiB), as httpClient
// goes. In network mode filtered the network rules must allow its host
// (Plan.Hosts).
var fetchKey = func(u string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// enableRepo enables dnf repository id for good: "epel" by installing
// epel-release if there is no EPEL yet, another by enabled=1 in its
// section of the .repo file that has it (dnf4 and dnf5 alike, no
// config-manager plugin needed). It says whether it changed anything.
func enableRepo(r *runner, id string) (bool, error) {
	if id == "epel" {
		if exists("/etc/yum.repos.d/epel.repo") {
			return false, nil
		}
		r.step("install epel-release")
		if r.dry {
			return true, nil
		}
		return true, r.run(nil, "dnf", "install", "-y", "epel-release")
	}
	files, _ := filepath.Glob(path("/etc/yum.repos.d/*.repo"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		nb, found, changed := setRepoEnabled(b, id)
		if !found {
			continue
		}
		if !changed {
			return false, nil
		}
		r.step("enable repository %s", id)
		if r.dry {
			return true, nil
		}
		return true, writeIfChanged(f, nb, 0o644)
	}
	return false, fmt.Errorf("no repository %s in /etc/yum.repos.d", id)
}

// setRepoEnabled sets enabled=1 in section [id] of a .repo file.
func setRepoEnabled(b []byte, id string) (out []byte, found, changed bool) {
	lines := strings.Split(string(b), "\n")
	in, set := false, false
	end := -1
	for i, l := range lines {
		tl := strings.TrimSpace(l)
		if strings.HasPrefix(tl, "[") && strings.HasSuffix(tl, "]") {
			if in && !set {
				end = i
			}
			in = tl == "["+id+"]"
			found = found || in
			continue
		}
		if in {
			k, v, ok := strings.Cut(tl, "=")
			if ok && strings.TrimSpace(k) == "enabled" {
				set = true
				if strings.TrimSpace(v) != "1" {
					lines[i], changed = "enabled=1", true
				}
			}
		}
	}
	if found && !set {
		if end < 0 {
			end = len(lines)
			for end > 0 && lines[end-1] == "" {
				end--
			}
		}
		lines = slices.Insert(lines, end, "enabled=1")
		changed = true
	}
	return []byte(strings.Join(lines, "\n")), found, changed
}

func userCurrent() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.Username, nil
}
