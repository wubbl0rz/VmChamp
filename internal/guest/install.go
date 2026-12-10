package guest

// vmchamp internal guest install: installs features (docker, build, mise, …),
// as root, when vmchamp builds a machine's feature layer (plan's
// LayerScript; the setting features=, vmchamp setup), with the distro's
// own package manager, directly: apt-get, dnf or pacman, systemctl,
// groupadd and usermod. Nothing in the machine runs it: features come
// only from the setting. Features only: a package is the distro's
// package manager's business (in the machine or a feature of the
// user's), this is no second package manager.
//
// A feature is a small manifest of ours (features/*.toml) or the
// user's, in TOML: the packages per distro (a dnf group as @id), repositories
// with a pinned key, repositories to enable, services, groups the user
// joins, an optional script. What a distro needs is picked by the
// precedence of Target.Keys. Install checks before it changes anything,
// so a second run with nothing missing takes no time, and records what
// it applied (AppliedFile).

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

// EngineVersion is the revision of how Install applies a feature (its
// steps, the files it writes): with the manifests' hashes, what a cached
// layer of features would be keyed on. 2: a script of a less specific
// key goes with the packages of a more specific one. 3: features only
// (no package names), ID_LIKE's nearest relative only, no repository
// added for a feature whose packages are all there.
const EngineVersion = 3

//go:embed features/*.toml
var featureFiles embed.FS

// Feature is one installable feature, as features/<name>.toml has it.
// Packages, NotHere, Repos, EnableRepos and Script are keyed by target,
// the most specific first (Target.Keys): "<ID>-<VERSION_ID>"
// (debian-13), "<ID>-<major>" (almalinux-9), "<ID>" (ubuntu), the
// nearest relative of ID_LIKE (debian, rhel, arch), "default". An empty
// list under a key means: nothing to install there (it still matches).
// A package "@id" is a dnf group (development-tools).
type Feature struct {
	Name     string              `json:"-" toml:"-"`
	Summary  string              `json:"summary" toml:"summary"`
	Packages map[string][]string `json:"packages,omitempty" toml:"packages,omitempty"`
	// NotHere is why the feature is refused on a target, if its key
	// comes before one of Packages' and Script's.
	NotHere map[string]string `json:"notHere,omitempty" toml:"notHere,omitempty"`
	Repos   map[string][]Repo `json:"repos,omitempty" toml:"repos,omitempty"`
	// EnableRepos are dnf repositories (of the distro) to enable for
	// good: "epel" installs epel-release if there is no EPEL yet, others
	// (crb, powertools) are set enabled=1 in their .repo file.
	EnableRepos map[string][]string `json:"enableRepos,omitempty" toml:"enableRepos,omitempty"`
	Services    []string            `json:"services,omitempty" toml:"services,omitempty"`
	Groups      []string            `json:"groups,omitempty" toml:"groups,omitempty"`
	// Script runs as root (sh -eu), after the packages, with
	// VMCHAMP_FEATURE, VMCHAMP_USER, VMCHAMP_FAMILY, VMCHAMP_PKG,
	// VMCHAMP_KIND, ID and VERSION_ID set (ScriptEnv), and HOME
	// (and GNUPGHOME) a dir of its own removed after the run
	// (privateHome): nothing goes under /home or /root. A key with
	// packages and no script takes the script of a less specific key.
	Script map[string]string `json:"script,omitempty" toml:"script,omitempty"`
	// Hosts are what Script downloads from, for the network rules of
	// network mode filtered (with the hosts of Repos).
	Hosts []string `json:"hosts,omitempty" toml:"hosts,omitempty"`

	// Sources are the ways to get the feature on a target, the
	// preferred first (e.g. the vendor's repository, then the
	// distro's own package): Resolve takes the first whose Probe
	// finds it published for this release. At a key, Sources take the
	// place of Packages, Repos and EnableRepos.
	Sources map[string][]Source `json:"sources,omitempty" toml:"sources,omitempty"`

	// Filter is what the feature brings to network mode filtered: its
	// groups and the rules a new rules file suggests. Not in Hash: a
	// change of it builds no new layer.
	Filter *Filter `json:"filter,omitempty" toml:"filter,omitempty"`

	// Requires is where it fits (backends, Linuxes), nil: everywhere.
	// Not in Hash either: the host checks it, nothing installs it.
	Requires *Requires `json:"requires,omitempty" toml:"requires,omitempty"`

	// Hash is the manifest's, for AppliedFile and a cache key: of what
	// it means (its values, as JSON), so a change of its comments or
	// layout builds no new layer; without Filter and Requires, which
	// nothing installs.
	Hash string `json:"-" toml:"-"`
	// User: the user's own feature (UserFeaturesDir), not a built-in.
	User bool   `json:"-" toml:"-"`
	raw  []byte // a user's feature's manifest, Canonical (Raw)
}

// Repo is a package repository with its signing key pinned by
// fingerprint. apt: a deb822 source (/etc/apt/sources.list.d/
// vmchamp-<name>.sources) with URL as URIs, Suites (default: the
// release's codename) and Components, the key as Signed-By, for this
// repository only. dnf: /etc/yum.repos.d/vmchamp-<name>.repo, URL as
// baseurl ($releasever, $basearch as dnf has them), gpgcheck with the
// key.
type Repo struct {
	Name        string `json:"name" toml:"name"`
	URL         string `json:"url" toml:"url"`
	Suites      string `json:"suites,omitempty" toml:"suites,omitempty"`
	Components  string `json:"components,omitempty" toml:"components,omitempty"`
	Key         string `json:"key" toml:"key"`
	Fingerprint string `json:"fingerprint" toml:"fingerprint"`
}

// Source is one way to get a feature: its packages, with the
// repositories they come from and the repositories to enable.
type Source struct {
	// Name says where it comes from, for --list and the record.
	Name string `json:"name" toml:"name"`
	// Probe is an https URL that is there (200) if this source has the
	// running release, and not (404) if not: then the next source is
	// taken. Any other answer is an error, not a reason to take
	// another source. $codename, $version_id, $major (of VERSION_ID)
	// and $arch (x86_64, aarch64) are the machine's. Only the last
	// source may be without one.
	Probe       string   `json:"probe,omitempty" toml:"probe,omitempty"`
	Packages    []string `json:"packages" toml:"packages"`
	Repos       []Repo   `json:"repos,omitempty" toml:"repos,omitempty"`
	EnableRepos []string `json:"enableRepos,omitempty" toml:"enableRepos,omitempty"`
}

var sourceNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 '._()+/-]*$`)

var (
	nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]*$`)
	// A package, or a dnf group as @id.
	pkgRE  = regexp.MustCompile(`^@?[A-Za-z0-9][A-Za-z0-9._+:@-]*$`)
	safeRE = regexp.MustCompile(`^[A-Za-z0-9 ._:/+@=~$-]*$`) // URLs, suites
	fprRE  = regexp.MustCompile(`^[0-9A-F]{40}([0-9A-F]{24})?$`)
	hostRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)
)

// Catalog is the features of this machine by name: the built-in ones
// and the user's own in UserFeaturesDir (vmchamp puts them there).
func Catalog() (map[string]*Feature, error) {
	b, err := Builtin()
	if err != nil {
		return nil, err
	}
	u, err := LoadUserFeatures(path(UserFeaturesDir), b)
	if err != nil {
		return nil, err
	}
	return CatalogWith(b, u), nil
}

// UserFeaturesDir is where a machine has the user's own features, as
// <name>.toml (without their comments: Canonical): vmchamp copies
// them there from the host's ~/.config/vmchamp/features at every
// start.
const UserFeaturesDir = "/etc/vmchamp/features"

// MaxUserFeature is the largest manifest of a user's feature without
// its comments (Canonical): they go into a machine on a command
// line, all of them together.
const MaxUserFeature = 16 << 10

// MaxUserFile is the largest file of a user's feature, comments and
// all.
const MaxUserFile = 64 << 10

// Ext is the extension of a feature's file: <name>.toml.
const Ext = ".toml"

// MaxUserFeatures is how many of them there may be.
const MaxUserFeatures = 32

// LoadUserFeatures reads the user's features in dir (<name>.toml; no
// dir: none), each checked as a built-in (ParseFeature). A name of
// builtin is an error, not an override: a built-in's name means the same
// feature in every machine, and the cache of installed features keys on it.
func LoadUserFeatures(dir string, builtin map[string]*Feature) (map[string]*Feature, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]*Feature{}, nil
	}
	if err != nil {
		return nil, err
	}
	u := map[string]*Feature{}
	var errs []error
	for _, e := range ents {
		n, ok := strings.CutSuffix(e.Name(), Ext)
		if !ok || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		file := filepath.Join(dir, e.Name())
		if _, ok := builtin[n]; ok {
			errs = append(errs, fmt.Errorf("%s: %s is a built-in feature: name yours otherwise", file, n))
			continue
		}
		fi, err := os.Stat(file)
		if err == nil && !fi.Mode().IsRegular() {
			err = errors.New("not a file")
		} else if err == nil && fi.Size() > MaxUserFile {
			err = fmt.Errorf("larger than %d KiB", MaxUserFile>>10)
		}
		var b []byte
		if err == nil {
			b, err = os.ReadFile(file)
		}
		var f *Feature
		if err == nil {
			f, err = ParseFeature(n, b)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", file, err))
			continue
		}
		f.User = true
		if f.raw, err = f.Canonical(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", file, err))
			continue
		}
		if len(f.raw) > MaxUserFeature {
			errs = append(errs, fmt.Errorf("%s: larger than %d KiB without its comments", file, MaxUserFeature>>10))
			continue
		}
		u[n] = f
	}
	if len(u) > MaxUserFeatures {
		errs = append(errs, fmt.Errorf("%s: more than %d features", dir, MaxUserFeatures))
	}
	return u, errors.Join(errs...)
}

// CatalogWith is builtin and user's features in one (LoadUserFeatures
// keeps their names apart).
func CatalogWith(builtin, user map[string]*Feature) map[string]*Feature {
	c := make(map[string]*Feature, len(builtin)+len(user))
	maps.Copy(c, builtin)
	maps.Copy(c, user)
	return c
}

// Raw is the manifest as it was read, without its comments and layout
// (Canonical), for a user's feature (to copy it into a machine); nil for
// a built-in.
func (f *Feature) Raw() []byte { return f.raw }

// ProbeSources is the source (Source.Name) each of names with sources
// on t takes now, as Resolve would choose it in a machine that has none
// of them yet: for the cache of installed features, on the host. An
// error if a probe cannot tell.
func ProbeSources(cat map[string]*Feature, names []string, t Target) (map[string]string, error) {
	got := map[string]string{}
	keys := t.Keys()
	for _, n := range names {
		f, ok := cat[n]
		if !ok {
			continue
		}
		// As Resolve: the first key the feature has anything for.
		var srcs []Source
		for _, k := range keys {
			_, okN := f.NotHere[k]
			_, okP := f.Packages[k]
			_, okS := f.Script[k]
			ss, okSrc := f.Sources[k]
			if okSrc {
				srcs = ss
			}
			if okN || okP || okS || okSrc {
				break
			}
		}
		if srcs == nil {
			continue
		}
		s, err := chooseSource(f, srcs, t, Applied{})
		if err != nil {
			return nil, err
		}
		got[n] = s.Name
	}
	return got, nil
}

// ValidName tells whether n can be a feature's name.
func ValidName(n string) bool { return nameRE.MatchString(n) }

// ParseOSRelease is the Target of an os-release file's text (its
// distro; nothing of how the machine runs).
func ParseOSRelease(s string) Target { return parseOSRelease(s) }

// Builtin is the built-in features by name.
func Builtin() (map[string]*Feature, error) {
	ents, err := fs.Glob(featureFiles, "features/*"+Ext)
	if err != nil {
		return nil, err
	}
	c := map[string]*Feature{}
	for _, e := range ents {
		b, err := featureFiles.ReadFile(e)
		if err != nil {
			return nil, err
		}
		f, err := ParseFeature(strings.TrimSuffix(filepath.Base(e), Ext), b)
		if err != nil {
			return nil, err
		}
		c[f.Name] = f
	}
	return c, nil
}

// BuiltinSource is the manifest of the built-in feature name as it is
// embedded, comments and all; false if there is none of the name.
func BuiltinSource(name string) ([]byte, bool) {
	if !nameRE.MatchString(name) {
		return nil, false
	}
	b, err := featureFiles.ReadFile("features/" + name + Ext)
	return b, err == nil
}

// ParseFeature reads and checks a manifest (TOML): known keys only,
// every name, URL and package against a narrow character set (they end
// up in files and command lines), repositories https with the key's
// full fingerprint.
func ParseFeature(name string, b []byte) (*Feature, error) {
	if !nameRE.MatchString(name) {
		return nil, fmt.Errorf("feature name %q: want lower case letters, digits, . _ + -", name)
	}
	d := toml.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	f := &Feature{Name: name}
	if err := d.Decode(f); err != nil {
		return nil, fmt.Errorf("feature %s: %w", name, tomlError(err))
	}
	bad := func(what, v string) error { return fmt.Errorf("feature %s: %s %q not allowed", name, what, v) }
	if len(f.Packages) == 0 && len(f.Script) == 0 && len(f.Sources) == 0 {
		return nil, fmt.Errorf("feature %s: no packages, sources or script", name)
	}
	checkPkgs := func(ps []string) error {
		for _, p := range ps {
			if !pkgRE.MatchString(p) {
				return bad("package", p)
			}
		}
		return nil
	}
	checkRepos := func(rs []Repo) error {
		for i, r := range rs {
			if !nameRE.MatchString(r.Name) {
				return bad("repository name", r.Name)
			}
			fp := strings.ReplaceAll(strings.ToUpper(r.Fingerprint), " ", "")
			if !fprRE.MatchString(fp) {
				return fmt.Errorf("feature %s: repository %s: want the key's full fingerprint (40 or 64 hex digits)", name, r.Name)
			}
			rs[i].Fingerprint = fp
			if !strings.HasPrefix(r.URL, "https://") || !strings.HasPrefix(r.Key, "https://") {
				return fmt.Errorf("feature %s: repository %s: url and key must be https", name, r.Name)
			}
			for _, v := range []string{r.URL, r.Suites, r.Components, r.Key} {
				if !safeRE.MatchString(v) {
					return bad("repository field", v)
				}
			}
		}
		return nil
	}
	checkEnable := func(rs []string) error {
		for _, r := range rs {
			if !nameRE.MatchString(r) {
				return bad("repository to enable", r)
			}
		}
		return nil
	}
	var errs []error
	for _, ps := range f.Packages {
		errs = append(errs, checkPkgs(ps))
	}
	for _, rs := range f.Repos {
		errs = append(errs, checkRepos(rs))
	}
	for _, rs := range f.EnableRepos {
		errs = append(errs, checkEnable(rs))
	}
	for k, ss := range f.Sources {
		if len(ss) == 0 {
			return nil, fmt.Errorf("feature %s: sources of %s: none", name, k)
		}
		for i, src := range ss {
			if !sourceNameRE.MatchString(src.Name) {
				errs = append(errs, bad("source name", src.Name))
			}
			if src.Probe != "" && (!strings.HasPrefix(src.Probe, "https://") || !safeRE.MatchString(src.Probe)) {
				errs = append(errs, bad("probe", src.Probe))
			}
			if src.Probe == "" && i < len(ss)-1 {
				return nil, fmt.Errorf("feature %s: sources of %s: only the last may be without a probe", name, k)
			}
			errs = append(errs, checkPkgs(src.Packages), checkRepos(src.Repos), checkEnable(src.EnableRepos))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	for _, s := range slices.Concat(f.Services, f.Groups) {
		if !nameRE.MatchString(s) {
			return nil, bad("service or group", s)
		}
	}
	for _, h := range f.Hosts {
		if !hostRE.MatchString(h) {
			return nil, bad("host", h)
		}
	}
	var keys []string
	for k := range f.NotHere {
		keys = append(keys, k)
	}
	for k := range f.Script {
		keys = append(keys, k)
	}
	for k := range f.Sources {
		keys = append(keys, k)
	}
	for _, k := range keys {
		if !keyRE.MatchString(k) {
			return nil, bad("target", k)
		}
	}
	if err := f.Filter.check(name); err != nil {
		return nil, err
	}
	if err := f.Requires.check(name); err != nil {
		return nil, err
	}
	h := *f
	h.Filter, h.Requires = nil, nil
	hashed, err := json.Marshal(&h)
	if err != nil {
		return nil, fmt.Errorf("feature %s: %w", name, err)
	}
	sum := sha256.Sum256(hashed)
	f.Hash = hex.EncodeToString(sum[:8])
	return f, nil
}

// tomlError is err of reading a manifest with the line it is at: every
// unknown key, or what does not read.
func tomlError(err error) error {
	var se *toml.StrictMissingError
	if errors.As(err, &se) {
		var errs []error
		for _, e := range se.Errors {
			row, _ := e.Position()
			errs = append(errs, fmt.Errorf("line %d: unknown key %s", row, strings.Join(e.Key(), ".")))
		}
		return errors.Join(errs...)
	}
	var de *toml.DecodeError
	if errors.As(err, &de) {
		row, _ := de.Position()
		return fmt.Errorf("line %d: %s", row, strings.TrimPrefix(de.Error(), "toml: "))
	}
	return err
}

// Canonical is f as a manifest without comments, in a layout of its
// own: what ParseFeature reads back as f, for a user's feature in a
// machine (Raw).
func (f *Feature) Canonical() ([]byte, error) {
	return toml.Marshal(f)
}

var keyRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// Target is the running machine: its distro, from /etc/os-release, and
// how it runs.
type Target struct {
	ID, VersionID, Codename string
	IDLike                  []string
	Systemd                 bool   // systemd runs (services can be started)
	PM                      string // the package manager: apt, dnf, pacman; "": none known
	Network                 string // the network mode, if recorded: filtered needs the network rules
}

// Keys are the manifest keys that match t, the most specific first. Of
// ID_LIKE only the first, the nearest relative, counts: the EL distros
// say "rhel centos fedora", and Fedora's packages are not theirs (a
// feature without an entry for rhel is an error there, not Fedora's
// names on AlmaLinux).
func (t Target) Keys() []string {
	var k []string
	if t.VersionID != "" {
		k = append(k, t.ID+"-"+t.VersionID)
		if major, _, ok := strings.Cut(t.VersionID, "."); ok {
			k = append(k, t.ID+"-"+major)
		}
	}
	k = append(k, t.ID)
	if len(t.IDLike) > 0 {
		k = append(k, t.IDLike[0])
	}
	return append(k, "default")
}

func (t Target) String() string {
	if t.VersionID == "" {
		return t.ID
	}
	return t.ID + " " + t.VersionID
}

// ReadTarget reads /etc/os-release (under Root) and how the machine runs.
func ReadTarget() (Target, error) {
	s := readString("/etc/os-release")
	if s == "" {
		s = readString("/usr/lib/os-release")
	}
	t := parseOSRelease(s)
	if t.ID == "" {
		return t, errors.New("/etc/os-release has no ID")
	}
	rec := readKV(path(InfoFile))
	t.Systemd = exists("/run/systemd/system")
	t.Network = rec[InfoNetwork]
	// Its own kernel's command line has its network mode (a vm's); a
	// container's is the host's.
	hostKernel := rec[InfoKernel] == InfoKernelHost || exists("/.dockerenv") || exists("/run/.containerenv")
	if !hostKernel {
		if m := parseCmdline(readString("/proc/cmdline"))[cmdlineNet]; m != "" {
			t.Network = m
		}
	}
	for _, pm := range []struct{ name, bin string }{{"apt", "/usr/bin/apt-get"}, {"dnf", "/usr/bin/dnf"}, {"pacman", "/usr/bin/pacman"}} {
		if exists(pm.bin) {
			t.PM = pm.name
			break
		}
	}
	return t, nil
}

func parseOSRelease(s string) Target {
	var t Target
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok {
			continue
		}
		if u, err := strconv.Unquote(v); err == nil {
			v = u
		} else {
			v = strings.Trim(v, `'"`)
		}
		switch k {
		case "ID":
			t.ID = v
		case "VERSION_ID":
			t.VersionID = v
		case "VERSION_CODENAME":
			t.Codename = v
		case "ID_LIKE":
			t.IDLike = strings.Fields(v)
		}
	}
	return t
}

// pick is the entry of m for the first key of keys it has.
func pick[V any](m map[string]V, keys []string) (V, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v, true
		}
	}
	var z V
	return z, false
}

// Plan is what a set of features needs on a target.
type Plan struct {
	Target   Target
	Features []*Feature
	Packages []string
	Repos    []Repo
	Enable   []string // dnf repositories to enable
	Services []string
	Groups   []string
	Scripts  []string // the names of the features with a script, in order
	// Sources are the Source.Name each feature with sources takes here.
	Sources map[string]string
	scripts map[string]string
	// repos are each feature's repositories, for the record.
	repos map[string][]string
	pkgs  map[string][]string
}

// Resolve picks what names need on t, each a feature of cat. A name that
// is none (a package, say), or a feature without an entry for t, is an
// error naming it.
func Resolve(cat map[string]*Feature, names []string, t Target) (*Plan, error) {
	p := &Plan{Target: t, Sources: map[string]string{}, scripts: map[string]string{}, repos: map[string][]string{}, pkgs: map[string][]string{}}
	applied := readApplied()
	keys := t.Keys()
	var errs []error
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			continue
		}
		seen[n] = true
		f, ok := cat[n]
		if !ok {
			errs = append(errs, notFeature(n, t))
			continue
		}
		var pkgs, enable []string
		var repos []Repo
		var script string
		var srcs []Source
		found, refused := false, false
		for _, k := range keys {
			if why, ok := f.NotHere[k]; ok {
				errs = append(errs, fmt.Errorf("%s is not for %s: %s", n, t, why))
				refused = true
				break
			}
			if ss, ok := f.Sources[k]; ok {
				srcs, script, found = ss, f.Script[k], true
				break
			}
			ps, okP := f.Packages[k]
			s, okS := f.Script[k]
			if okP || okS {
				pkgs, script, found = ps, s, true
				break
			}
		}
		if refused {
			continue
		}
		if !found {
			errs = append(errs, fmt.Errorf("feature %s has no entry for %s", n, t))
			continue
		}
		if script == "" {
			// A key with packages only: the script of a less specific
			// one ("default", say) goes with them.
			script, _ = pick(f.Script, keys)
		}
		if srcs != nil {
			src, err := chooseSource(f, srcs, t, applied)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			pkgs, repos, enable = src.Packages, src.Repos, src.EnableRepos
			p.Sources[f.Name] = src.Name
		} else {
			repos, _ = pick(f.Repos, keys)
			enable, _ = pick(f.EnableRepos, keys)
		}
		if len(pkgs) > 0 && t.PM == "" {
			errs = append(errs, fmt.Errorf("%s: this machine has neither apt-get, dnf nor pacman", n))
			continue
		}
		if (len(repos) > 0 || len(enable) > 0) && t.PM == "pacman" {
			errs = append(errs, fmt.Errorf("%s: repositories on pacman are not supported", n))
			continue
		}
		if len(enable) > 0 && t.PM != "dnf" {
			errs = append(errs, fmt.Errorf("%s: enableRepos is for dnf only", n))
			continue
		}
		p.Features = append(p.Features, f)
		p.Packages = appendNew(p.Packages, pkgs...)
		p.pkgs[f.Name] = pkgs
		for _, r := range repos {
			p.repos[f.Name] = append(p.repos[f.Name], r.Name)
			if !slices.ContainsFunc(p.Repos, func(o Repo) bool { return o.Name == r.Name }) {
				p.Repos = append(p.Repos, r)
			}
		}
		p.Enable = appendNew(p.Enable, enable...)
		p.Services = appendNew(p.Services, f.Services...)
		p.Groups = appendNew(p.Groups, f.Groups...)
		if script != "" {
			p.Scripts = append(p.Scripts, f.Name)
			p.scripts[f.Name] = script
		}
	}
	return p, errors.Join(errs...)
}

// notFeature is the error for a name n that is no feature: where its
// package comes from instead.
func notFeature(n string, t Target) error {
	how := "the distro's package manager (apt-get, dnf, pacman)"
	if nameRE.MatchString(n) {
		switch t.PM {
		case "apt":
			how = "apt-get: sudo apt-get install " + n
		case "dnf":
			how = "dnf: sudo dnf install " + n
		case "pacman":
			how = "pacman: sudo pacman -Syu " + n
		}
	}
	return fmt.Errorf("%q is not a feature (vmchamp setup lists them); install packages with %s", n, how)
}

func appendNew(l []string, vs ...string) []string {
	for _, v := range vs {
		if !slices.Contains(l, v) {
			l = append(l, v)
		}
	}
	return l
}

// Hosts are the hosts p downloads from besides the distro's own
// repositories: its repositories' and keys', and its features' Hosts.
func (p *Plan) Hosts() []string {
	var hs []string
	for _, r := range p.Repos {
		for _, u := range []string{r.URL, r.Key} {
			h, _, _ := strings.Cut(strings.TrimPrefix(u, "https://"), "/")
			hs = appendNew(hs, h)
		}
	}
	for _, f := range p.Features {
		hs = appendNew(hs, f.Hosts...)
	}
	return hs
}

// InstallDir holds AppliedFile, the lock and the log of the last run.
const InstallDir = "/var/lib/vmchamp/install"

// AppliedFile records the features applied, for --list, a later run
// and (later) layer caching.
const AppliedFile = InstallDir + "/applied.json"

// Applied is the record in AppliedFile. A cached layer of features
// would be keyed on the base, the feature names with their Hash, and
// Engine.
type Applied struct {
	Engine   int                       `json:"engine"` // EngineVersion of the last run
	Distro   string                    `json:"distro"` // ID VERSION_ID
	Features map[string]AppliedFeature `json:"features"`
}

// AppliedFeature is one feature in Applied.
type AppliedFeature struct {
	Hash     string   `json:"hash"`
	Packages []string `json:"packages,omitempty"`
	Repos    []string `json:"repos,omitempty"`
	// Source is the Source.Name it came from, for a feature with
	// sources: a later run keeps it.
	Source string `json:"source,omitempty"`
}

func readApplied() Applied {
	a := Applied{Features: map[string]AppliedFeature{}}
	if b, err := os.ReadFile(path(AppliedFile)); err == nil {
		_ = json.Unmarshal(b, &a)
		if a.Features == nil {
			a.Features = map[string]AppliedFeature{}
		}
	}
	return a
}

// InstallOptions are vmchamp internal guest install's flags.
type InstallOptions struct {
	DryRun bool
	User   string // the machine's user, who joins groups
	// Kind is the machine's kind, vm or container (plan.InfoKindVM,
	// InfoKindContainer), for VMCHAMP_KIND; "": InfoFile's, if any.
	Kind  string
	Names []string
}

// ParseInstallArgs reads `vmchamp internal guest install [--dry-run] [--user=u]
// name…`.
func ParseInstallArgs(args []string) (InstallOptions, error) {
	var o InstallOptions
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--dry-run" || a == "-n":
			o.DryRun = true
		case strings.HasPrefix(a, "--user="):
			o.User = strings.TrimPrefix(a, "--user=")
		case strings.HasPrefix(a, "--kind="):
			o.Kind = strings.TrimPrefix(a, "--kind=")
		case a == "-h" || a == "--help":
			return o, ErrHelp
		case a == "--":
			o.Names = append(o.Names, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(a, "-"):
			return o, fmt.Errorf("unknown flag %s", a)
		default:
			o.Names = append(o.Names, a)
		}
	}
	if len(o.Names) == 0 {
		return o, ErrUsage
	}
	return o, nil
}

// ErrUsage asks for InstallUsage.
var ErrUsage = errors.New("usage")

// ErrHelp asks for InstallUsage on purpose (--help): not an error.
var ErrHelp = errors.New("help")

// InstallUsage is vmchamp internal guest install --help.
const InstallUsage = `usage: vmchamp internal guest install [--dry-run] [--user=name] [--kind=vm|container] [--] feature…
Installs features as root, with the distro's package manager: vmchamp
runs it when it builds a machine's feature layer (the setting features=,
vmchamp setup on the host). Running it again changes only what is
missing. --dry-run says what it would do. A service that does not start
is a warning, not an error.`

// ErrNotRoot is Install's refusal when not run as root: only vmchamp's
// layer build runs it.
var ErrNotRoot = errors.New("installs as root only, in vmchamp's layer build: pick features with vmchamp setup on the host")

// Install is vmchamp internal guest install.
func Install(out io.Writer, args []string) error {
	o, err := ParseInstallArgs(args)
	if err != nil {
		return err
	}
	if !o.DryRun && os.Geteuid() != 0 {
		return ErrNotRoot
	}
	cat, err := Catalog()
	if err != nil {
		return err
	}
	t, err := ReadTarget()
	if err != nil {
		return fmt.Errorf("which distro: %w", err)
	}
	p, err := Resolve(cat, o.Names, t)
	if err != nil {
		return err
	}
	return apply(out, p, o)
}
