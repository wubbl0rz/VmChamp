package plan

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The login greeting: fastfetch in vmchamp's colors and cup, the same on
// every distro; a user's own fastfetch config wins. Setup writes the configs
// at every start, as the title underline is a gradient as long as user@host
// (fastfetch's own separator cannot color each character).
const (
	FastfetchConfig      = "/etc/vmchamp/fastfetch.jsonc"
	FastfetchConfigLight = "/etc/vmchamp/fastfetch-light.jsonc"
)

// fastfetchUserConfigs are where fastfetch looks for configs not vmchamp's;
// with one present the greeting is plain fastfetch.
var fastfetchUserConfigs = []string{
	`${XDG_CONFIG_HOME:-$HOME/.config}/fastfetch/config.jsonc`,
	`$HOME/.config/fastfetch/config.jsonc`,
	`/etc/xdg/fastfetch/config.jsonc`,
	`/etc/fastfetch/config.jsonc`,
}

// rgb is a 24-bit color.
type rgb struct{ r, g, b uint8 }

// sgr is c as an SGR foreground parameter, which all fastfetch 2.x pass
// through ("#rrggbb" only newer ones).
func (c rgb) sgr() string { return fmt.Sprintf("38;2;%d;%d;%d", c.r, c.g, c.b) }

// logoStops are the logo gradient's stops (ui.LogoStops).
func logoStops(light bool) [3]rgb {
	var out [3]rgb
	for i, c := range ui.LogoStops(light) {
		out[i] = rgb{c.R, c.G, c.B}
	}
	return out
}

// gradient is n colors running through stops, hitting the first and last exactly.
func gradient(stops [3]rgb, n int) []rgb {
	cs := make([]rgb, n)
	lerp := func(a, b uint8, t float64) uint8 { return uint8(float64(a) + (float64(b)-float64(a))*t + 0.5) }
	for i := range cs {
		t := 0.0
		if n > 1 {
			t = float64(i) / float64(n-1)
		}
		a, b := stops[0], stops[1]
		if t > 0.5 {
			a, b, t = stops[1], stops[2], t-0.5
		}
		t *= 2
		cs[i] = rgb{lerp(a.r, b.r, t), lerp(a.g, b.g, t), lerp(a.b, b.b, t)}
	}
	return cs
}

// fastfetchModules are the greeting's few facts. Their keys run the gradient
// backwards: the last key, above the prompt, is orange, not gold next to the
// filtered mode's gold.
var fastfetchModules = []map[string]any{
	{"type": "os", "key": "OS", "format": "{pretty-name}"},
	{"type": "memory", "key": "Memory", "format": "{used} / {total}"},
	{"type": "disk", "key": "Disk", "folders": "/", "format": "{size-used} / {size-total}"},
}

// fastfetchCup is the greeting's logo, a gradient step per line ($1..$4).
var fastfetchCup = ui.Cup

// fastfetchJSON is the greeting's fastfetch config for title (user@host).
func fastfetchJSON(title string, light bool) string {
	stops := logoStops(light)
	var sep strings.Builder
	for _, c := range gradient(stops, len([]rune(title))) {
		sep.WriteString("\033[" + c.sgr() + "m─")
	}
	sep.WriteString("\033[0m")
	var cup strings.Builder
	colors := map[string]string{}
	for i, c := range gradient(stops, len(fastfetchCup)) {
		n := fmt.Sprint(i + 1)
		cup.WriteString("$" + n + fastfetchCup[i] + "\n")
		colors[n] = c.sgr()
	}
	logo := map[string]any{"type": "data", "source": cup.String(), "color": colors,
		"padding": map[string]int{"left": 1, "right": 2}}
	modules := []any{
		map[string]any{"type": "title", "color": map[string]string{"user": stops[0].sgr(), "host": stops[2].sgr()}},
		map[string]any{"type": "custom", "format": sep.String()},
	}
	keys := gradient(stops, len(fastfetchModules))
	for i, m := range fastfetchModules {
		mod := map[string]any{"keyColor": keys[len(keys)-1-i].sgr()}
		for k, v := range m {
			mod[k] = v
		}
		modules = append(modules, mod)
	}
	modules = append(modules, "break")
	b, err := json.MarshalIndent(map[string]any{"logo": logo, "modules": modules}, "", "  ")
	if err != nil {
		panic(err)
	}
	theme := "dark"
	if light {
		theme = "light"
	}
	return "// vmchamp's fastfetch greeting (installed by vmchamp, written anew at every\n" +
		"// start), the " + theme + " terminal's: the login shows it unless you have a\n" +
		"// fastfetch config of your own (~/.config/fastfetch/config.jsonc).\n" +
		string(b) + "\n"
}

// fastfetchSetup writes the greeting's configs for m's user and hostname.
func fastfetchSetup(m Machine) []string {
	host, _, _ := strings.Cut(m.Hostname, ".") // fastfetch's title: the short name
	title := m.User + "@" + host
	return []string{
		`printf '%s' ` + shq.Quote(fastfetchJSON(title, false)) + ` > ` + FastfetchConfig,
		`printf '%s' ` + shq.Quote(fastfetchJSON(title, true)) + ` > ` + FastfetchConfigLight,
		`chmod 644 ` + FastfetchConfig + ` ` + FastfetchConfigLight,
	}
}

// fastfetchScript (POSIX sh, for any login shell) greets once per ssh
// session with a terminal, not in tmux. Only interactive shells count:
// RHEL's /etc/bashrc sources profile.d into /dev/null for the bash -c start
// runs before the login shell, which would otherwise eat the greeting.
func fastfetchScript(infoFile, themeFile, dark, light string, userConfigs []string) string {
	q := make([]string, len(userConfigs))
	for i, c := range userConfigs {
		q[i] = `"` + c + `"`
	}
	s := `# vmchamp's login greeting (installed by vmchamp): fastfetch, once per ssh
# session, in vmchamp's colors, unless you have a fastfetch config of your own.
case $- in *i*)
  if [ -n "$SSH_TTY" ] && [ -z "$TMUX" ] && [ -z "$VMCHAMP_GREETED" ] && command -v fastfetch >/dev/null; then
    export VMCHAMP_GREETED=1
    __vmchamp_c=@DARK@
    for __vmchamp_f in @USER@; do
      if [ -e "$__vmchamp_f" ]; then __vmchamp_c=; fi
    done
    if [ -n "$__vmchamp_c" ]; then
      __vmchamp_t=
      if [ -r @INFO@ ]; then
        while IFS='=' read -r __vmchamp_k __vmchamp_v; do
          if [ "$__vmchamp_k" = theme ]; then __vmchamp_t=$__vmchamp_v; fi
        done <@INFO@
      fi
      @FALLBACK@
      if [ "$__vmchamp_t" = light ]; then __vmchamp_c=@LIGHT@; fi
      if [ ! -r "$__vmchamp_c" ]; then __vmchamp_c=; fi
    fi
    if [ -n "$__vmchamp_c" ]; then fastfetch -c "$__vmchamp_c"; else fastfetch; fi
    unset __vmchamp_c __vmchamp_f __vmchamp_t __vmchamp_k __vmchamp_v
  fi
esac
`
	return strings.NewReplacer(
		"@DARK@", shq.Quote(dark), "@LIGHT@", shq.Quote(light), "@INFO@", shq.Quote(infoFile),
		"@USER@", strings.Join(q, " "),
		"@FALLBACK@", strings.Join(themeFallback("__vmchamp_t", themeFile), "\n      "),
	).Replace(s)
}

// fastfetchLogin is the greeting's /etc/profile.d script.
var fastfetchLogin = fastfetchScript(InfoFile, ThemeFile, FastfetchConfig, FastfetchConfigLight, fastfetchUserConfigs)
