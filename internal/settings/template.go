package settings

// Setup templates: settings of a project and its network rules under a
// name, to start another project from (vmchamp setup --from NAME). A file
// per template, the user's in project.TemplatesDir, vmchamp's embedded,
// both read by ParseTemplate. Applying one is setup KEY=VALUE with the
// template's keys (Pairs): no link stays but the name in the settings.

import (
	"cmp"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/tomlkv"
)

//go:embed templates/*.toml
var templateFiles embed.FS

const (
	// TemplateExt is the extension of a template's file.
	TemplateExt = ".toml"
	// maxTemplate is the largest template file read, in bytes.
	maxTemplate = 256 << 10
	// maxSummary is the longest summary, in characters.
	maxSummary = 100
)

// notInTemplate are the setup keys no template holds, and why: they are of
// one project or of this host. auth may hold the logins but not ssh, whose
// keys are ssh_keys.
var notInTemplate = map[string]string{
	"name":      "each project has its own",
	"mounts":    "they are directories of one host",
	"devices":   "they are devices of one host",
	"ssh_keys":  "keys are given to each machine by hand",
	"git_name":  "it is taken from the host",
	"git_email": "it is taken from the host",
}

// Template is a named set of settings, with network rules.
type Template struct {
	Name    string
	Summary string // one line, "" none
	// Rules are the lines of a rules file, as written; "" none.
	Rules string
	// Path is the file of a template of the user's, "" for vmchamp's.
	Path string

	keys map[string]string // setup keys, values as tomlkv.Text has them
}

// TemplateKeys are the setup keys a template may hold, in the file's order.
func TemplateKeys() []string {
	return slices.DeleteFunc(SetupKeys(), func(k string) bool { return notInTemplate[k] != "" })
}

// Value is the template's value of key as text (a list by commas); ok:
// the template sets it.
func (t *Template) Value(key string) (v string, ok bool) {
	v, ok = t.keys[key]
	return v, ok
}

// NewTemplate is the template name of s and rules. Every key it can hold
// is in it, also at its default, but those s's backend does not take: used
// on a project with settings, it sets them back too.
func NewTemplate(name, summary string, s *Settings, rules string) *Template {
	t := &Template{Name: name, Summary: summary, Rules: rules, keys: map[string]string{}}
	vm := engine.CapsOf(s.Backend).Kind == engine.KindVM
	all := map[string]string{}
	for _, kv := range s.pairs() {
		all[kv[0]] = kv[1]
	}
	all["gpu"] = cmp.Or(s.GPU, engine.GPUOff)
	all["auth"] = strings.Join(slices.DeleteFunc(slices.Clone(s.Auth), func(a string) bool { return a == "ssh" }), ",")
	for _, k := range TemplateKeys() {
		switch {
		case sizeKeys[k] && !s.Sizes().Has(k),
			(k == "gpu" || k == "gpu_memory" || k == "arch") && !vm,
			k == "arch" && s.Arch == "",
			k == "gpu_memory" && s.GPUMemMiB == 0:
			continue
		}
		t.keys[k] = all[k]
	}
	return t
}

// Format is t's file, as ParseTemplate reads it.
func (t *Template) Format() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# vmchamp template; use it: vmchamp setup --from %s\n", t.Name)
	if t.Summary != "" {
		fmt.Fprintf(&b, "summary = %s\n", tomlkv.Quote(t.Summary))
	}
	for _, k := range TemplateKeys() {
		if v, ok := t.keys[k]; ok {
			fmt.Fprintf(&b, "%s = %s\n", k, tomlkv.Format(keyKinds[k], v))
		}
	}
	if t.Rules != "" {
		fmt.Fprintf(&b, "\n# The network rules, for mode filtered.\nrules = %s\n", tomlLines(t.Rules))
	}
	return []byte(b.String())
}

// tomlLines is s as a TOML string: as it is between ”' where that can
// hold it, else quoted on one line.
func tomlLines(s string) string {
	odd := func(r rune) bool { return r != '\n' && r != '\t' && unicode.IsControl(r) }
	if strings.Contains(s, "''") || !strings.HasSuffix(s, "\n") || strings.ContainsFunc(s, odd) {
		return tomlkv.Quote(s)
	}
	return "'''\n" + s + "'''"
}

// ParseTemplate reads the file b of the template name. What this host
// lacks for a value is no error here: Pairs' keys are checked when they
// are set.
func ParseTemplate(name string, b []byte) (*Template, error) {
	if !utf8.Valid(b) {
		return nil, errors.New("not UTF-8 text")
	}
	m, err := tomlkv.Decode(b)
	if err != nil {
		return nil, err
	}
	t := &Template{Name: name, keys: map[string]string{}}
	keys := slices.SortedFunc(maps.Keys(m), func(a, c string) int {
		return cmp.Or(cmp.Compare(tomlkv.Line(b, a), tomlkv.Line(b, c)), cmp.Compare(a, c))
	})
	for _, k := range keys {
		if err := t.parseKey(k, m[k]); err != nil {
			return nil, keyError(b, k, err)
		}
	}
	return t, nil
}

func (t *Template) parseKey(k string, val any) error {
	switch k {
	case "summary", "rules":
		v, err := tomlkv.Text(tomlkv.String, val)
		if err != nil {
			return err
		}
		if k == "rules" {
			t.Rules = v
			return nil
		}
		if strings.ContainsFunc(v, func(r rune) bool { return !unicode.IsPrint(r) }) || utf8.RuneCountInString(v) > maxSummary {
			return fmt.Errorf("want one line of at most %d characters", maxSummary)
		}
		t.Summary = v
		return nil
	}
	if why := notInTemplate[k]; why != "" {
		return fmt.Errorf("not in a template: %s", why)
	}
	if !slices.Contains(TemplateKeys(), k) {
		return fmt.Errorf("unknown key (a template has summary, rules, %s)", strings.Join(TemplateKeys(), ", "))
	}
	v, err := tomlkv.Text(keyKinds[k], val)
	if err != nil {
		return err
	}
	switch nets := engine.CapsOf(engine.BackendVM).Networks(true); k {
	case "backend": // setText refuses vm where none runs
		if !slices.Contains(engine.Backends, v) {
			return fmt.Errorf("%q is not a backend: %s", v, strings.Join(engine.Backends, ", "))
		}
	case "distro": // setText refuses one without an image for this host
		if plan.DistroByName(v) == nil {
			return fmt.Errorf("%q is not a known Linux", v)
		}
	case "network":
		if !slices.Contains(nets, v) {
			return fmt.Errorf("%q is not a network: %s", v, strings.Join(nets, ", "))
		}
	default:
		if err := (&Settings{}).setText(k, v); err != nil {
			return err
		}
		if k == "auth" && slices.Contains(strings.Split(v, ","), "ssh") {
			return errors.New("ssh is not in a template: " + notInTemplate["ssh_keys"])
		}
	}
	t.keys[k] = v
	return nil
}

// Pairs are the KEY=VALUE for setup of the template with those of over
// (the user's) in place of its own. A key of the template that only goes
// with what over changed is left out: a vm's with another backend, the GPU
// memory with gpu=off.
func (t *Template) Pairs(over []string) []string {
	given := map[string]string{}
	for _, a := range over {
		k, v, _ := strings.Cut(a, "=")
		given[k] = v
	}
	var ps []string
	for _, k := range TemplateKeys() {
		v, ok := t.keys[k]
		if _, own := given[k]; !ok || own {
			continue
		}
		if b, own := given["backend"]; own && b != t.keys["backend"] {
			c := engine.CapsOf(strings.ToLower(strings.TrimSpace(b)))
			if sizeKeys[k] && !c.Sizes.Has(k) || (k == "arch" || k == "gpu" || k == "gpu_memory") && c.Kind != engine.KindVM {
				continue
			}
		}
		if g, own := given["gpu"]; own && k == "gpu_memory" {
			if g, err := engine.ParseGPU(g); err != nil || g == "" {
				continue
			}
		}
		switch k {
		case "memory", "gpu_memory":
			v += "M"
		case "disk":
			v += "G"
		}
		ps = append(ps, k+"="+v)
	}
	return append(ps, over...)
}

// TemplateChanges are the keys of t that s has otherwise than cur, in the
// file's order.
func TemplateChanges(t *Template, cur, s *Settings) []string {
	was := cur.pairs()
	var ks []string
	for i, kv := range s.pairs() {
		if _, ok := t.keys[kv[0]]; ok && was[i][1] != kv[1] {
			ks = append(ks, kv[0])
		}
	}
	return ks
}

// ShippedTemplate tells whether name is a template of vmchamp's.
func ShippedTemplate(name string) bool {
	_, err := fs.Stat(templateFiles, "templates/"+name+TemplateExt)
	return err == nil && project.ValidName(name)
}

// ErrNoTemplate: there is no template of the name.
var ErrNoTemplate = errors.New("no such template")

// LoadTemplate is the template name, the user's or vmchamp's.
func LoadTemplate(name string) (*Template, error) {
	if !project.ValidName(name) {
		return nil, ErrNoTemplate
	}
	if ShippedTemplate(name) {
		b, err := templateFiles.ReadFile("templates/" + name + TemplateExt)
		if err != nil {
			return nil, err
		}
		return ParseTemplate(name, b)
	}
	dir, err := project.TemplatesDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, name+TemplateExt)
	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, ErrNoTemplate
	case err != nil:
		return nil, err
	case !fi.Mode().IsRegular():
		return nil, fmt.Errorf("%s: not a file", path)
	case fi.Size() > maxTemplate:
		return nil, fmt.Errorf("%s: larger than %d KiB", path, maxTemplate>>10)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	t, err := ParseTemplate(name, b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	t.Path = path
	return t, nil
}

// Templates are the templates there are, the user's first, each by name;
// a file that does not read is in errs, not in the list.
func Templates() (ts []*Template, errs []error) {
	load := func(f fs.FS, own bool) {
		ents, err := fs.ReadDir(f, ".")
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
		for _, e := range ents {
			n, ok := strings.CutSuffix(e.Name(), TemplateExt)
			if !ok || strings.HasPrefix(n, ".") {
				continue
			}
			if own && ShippedTemplate(n) {
				errs = append(errs, fmt.Errorf("your template %s is not used: vmchamp has one of that name, name yours otherwise", n))
				continue
			}
			t, err := LoadTemplate(n)
			if errors.Is(err, ErrNoTemplate) {
				err = fmt.Errorf("%s: %q is not a name for a template (a-z, 0-9, - and _, at most 32)", e.Name(), n)
			}
			if err != nil {
				errs = append(errs, err)
				continue
			}
			ts = append(ts, t)
		}
	}
	if dir, err := project.TemplatesDir(); err != nil {
		errs = append(errs, err)
	} else {
		load(os.DirFS(dir), true)
	}
	if sub, err := fs.Sub(templateFiles, "templates"); err == nil {
		load(sub, false)
	}
	return ts, errs
}
