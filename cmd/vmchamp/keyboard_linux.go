package main

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// hostKeyboard is this host's keyboard layout (the first one) for the
// session on a GPU machine's screen: the desktop's own setting first
// (KDE's kxkbrc, GNOME's input sources), then the system's (X11's
// 00-keyboard.conf as localectl writes it, Debian's /etc/default/keyboard).
// Zero if none is found or it is no valid layout.
func hostKeyboard() guest.Keyboard {
	home, _ := os.UserHomeDir()
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" && home != "" {
		cfg = filepath.Join(home, ".config")
	}
	for _, f := range []func() (string, string){
		func() (string, string) { return kxkbLayout(filepath.Join(cfg, "kxkbrc")) },
		gnomeLayout,
		func() (string, string) { return xorgLayout("/etc/X11/xorg.conf.d/00-keyboard.conf") },
		func() (string, string) { return debianLayout("/etc/default/keyboard") },
	} {
		l, v := f()
		if l == "" {
			continue
		}
		s := first(l)
		if v = first(v); v != "" {
			s += ":" + v
		}
		if kb, err := guest.ParseKeyboard(s); err == nil {
			return kb
		}
	}
	return guest.Keyboard{}
}

// first is the first of a comma list ("de,us" is "de").
func first(s string) string {
	s, _, _ = strings.Cut(s, ",")
	return strings.TrimSpace(s)
}

// iniValues are KEY=VALUE lines of a file (quotes taken off).
func iniValues(path string) map[string]string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	m := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if ok {
			m[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), "\"'")
		}
	}
	return m
}

// kxkbLayout: Plasma's LayoutList and VariantList ([Layout]).
func kxkbLayout(path string) (string, string) {
	m := iniValues(path)
	return m["LayoutList"], m["VariantList"]
}

// debianLayout: XKBLAYOUT and XKBVARIANT.
func debianLayout(path string) (string, string) {
	m := iniValues(path)
	return m["XKBLAYOUT"], m["XKBVARIANT"]
}

var xorgOptRE = regexp.MustCompile(`(?i)Option\s+"Xkb(Layout|Variant)"\s+"([^"]*)"`)

// xorgLayout: Option "XkbLayout" and "XkbVariant" of an xorg.conf file.
func xorgLayout(path string) (string, string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	var l, v string
	for _, m := range xorgOptRE.FindAllStringSubmatch(string(b), -1) {
		if strings.EqualFold(m[1], "layout") {
			l = m[2]
		} else {
			v = m[2]
		}
	}
	return l, v
}

var gnomeSourceRE = regexp.MustCompile(`\('xkb', '([^']+)'\)`)

// gnomeLayout: GNOME's first xkb input source ('de+nodeadkeys').
func gnomeLayout() (string, string) {
	if _, err := exec.LookPath("gsettings"); err != nil || !strings.Contains(os.Getenv("XDG_CURRENT_DESKTOP"), "GNOME") {
		return "", ""
	}
	out, err := exec.Command("gsettings", "get", "org.gnome.desktop.input-sources", "sources").Output()
	if err != nil {
		return "", ""
	}
	return gnomeSource(string(out))
}

// gnomeSource is the layout and variant of gsettings' sources output.
func gnomeSource(out string) (string, string) {
	m := gnomeSourceRE.FindStringSubmatch(out)
	if m == nil {
		return "", ""
	}
	l, v, _ := strings.Cut(m[1], "+")
	return l, v
}
