package plan

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The login greeting: fastfetch, once per ssh session (fastfetchLogin),
// in vmchamp's colors rather than the distro's: the title's user in the
// logo's orange, its host in the logo's gold, the line under it and the
// module keys running through the logo's gradient, on every distro the
// same, beside vmchamp's cup (not the distro's logo), few facts. The
// values in the terminal's color. A fastfetch config of the user's
// wins: then it is plain fastfetch.
//
// Setup writes the configs at every start (fastfetchSetup): the line
// under the title is a gradient as long as the title, the user@host it
// knows (fastfetch's own separator cannot color each character).
const (
	FastfetchConfig      = "/etc/vmchamp/fastfetch.jsonc"
	FastfetchConfigLight = "/etc/vmchamp/fastfetch-light.jsonc"
)

// fastfetchUserConfigs are the fastfetch configs that are not vmchamp's
// (the user's, an admin's): where one is, the greeting is plain
// fastfetch, which reads it. As fastfetch looks for them.
var fastfetchUserConfigs = []string{
	`${XDG_CONFIG_HOME:-$HOME/.config}/fastfetch/config.jsonc`,
	`$HOME/.config/fastfetch/config.jsonc`,
	`/etc/xdg/fastfetch/config.jsonc`,
	`/etc/fastfetch/config.jsonc`,
}

// rgb is a 24-bit color.
type rgb struct{ r, g, b uint8 }

// sgr is c as an SGR foreground parameter: 24-bit, written as fastfetch
// passes it to the terminal (all its 2.x versions; "#rrggbb" only the
// newer ones).
func (c rgb) sgr() string { return fmt.Sprintf("38;2;%d;%d;%d", c.r, c.g, c.b) }

// logoStops are the stops of the logo's gradient (ui.LogoStops: the
// logo's own on a dark terminal, darker on a light one).
func logoStops(light bool) [3]rgb {
	var out [3]rgb
	for i, c := range ui.LogoStops(light) {
		out[i] = rgb{c.R, c.G, c.B}
	}
	return out
}

// gradient is n colors running through stops, the first the first stop,
// the middle one (of an odd n) the middle stop, the last the last stop.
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

// fastfetchModules are the greeting's few facts: the system, memory and
// disk, short (no architecture, no percentages), keyed as here. The keys
// run back through the gradient, gold to orange: the last key sits above
// the prompt, whose filtered gold would else meet the gradient's gold.
var fastfetchModules = []map[string]any{
	{"type": "os", "key": "OS", "format": "{pretty-name}"},
	{"type": "memory", "key": "Memory", "format": "{used} / {total}"},
	{"type": "disk", "key": "Disk", "folders": "/", "format": "{size-used} / {size-total}"},
}

// fastfetchCup is the greeting's logo: vmchamp's cup with a 1, each line
// one step of the gradient ($1 to $4, fastfetch's logo colors).
var fastfetchCup = []string{"┌─────┐", "╰╮ 1 ╭╯", " ╰─┬─╯", "  ═╧═"}

// fastfetchJSON is the fastfetch config of the greeting for title
// (user@host, the separator's length), light the light terminal's.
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

// fastfetchSetup is Setup's part that writes the greeting's configs
// (FastfetchConfig, FastfetchConfigLight) for m's user and hostname.
func fastfetchSetup(m Machine) []string {
	host, _, _ := strings.Cut(m.Hostname, ".") // fastfetch's title: the short name
	title := m.User + "@" + host
	return []string{
		`printf '%s' ` + shq.Quote(fastfetchJSON(title, false)) + ` > ` + FastfetchConfig,
		`printf '%s' ` + shq.Quote(fastfetchJSON(title, true)) + ` > ` + FastfetchConfigLight,
		`chmod 644 ` + FastfetchConfig + ` ` + FastfetchConfigLight,
	}
}

// fastfetchScript is /etc/profile.d's script that shows fastfetch on an
// ssh login: once per session, not in tmux's shells nor without a
// terminal (scp, an editor's remote shell, ssh running a command). Only
// an interactive shell counts: RHEL's /etc/bashrc reads profile.d into
// /dev/null for the bash -c that ssh runs before the login shell of
// vmchamp start, which would else take the greeting. With vmchamp's
// config (dark, light: the theme as the prompt decides it, from
// infoFile and themeFile), unless a fastfetch config of the user's is
// there (userConfigs). POSIX sh: any login shell may read profile.d.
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

// fastfetchLogin is the greeting's /etc/profile.d script (fastfetchScript).
var fastfetchLogin = fastfetchScript(InfoFile, ThemeFile, FastfetchConfig, FastfetchConfigLight, fastfetchUserConfigs)
