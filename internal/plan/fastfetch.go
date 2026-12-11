package plan

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The login greeting: fastfetch in vmchamp's colors with the logo of the
// day (greetLogo), the same on every distro; a user's own fastfetch config
// wins. Setup writes the logos and their configs into FastfetchDir at every
// start, as the title underline is a gradient as long as user@host
// (fastfetch's own separator cannot color each character): LOGO.txt, and
// LOGO.jsonc and LOGO-light.jsonc for a dark and a light terminal. The
// login picks one by its date.
const FastfetchDir = "/etc/vmchamp/fastfetch"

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

// greetLogoFile is logo l as fastfetch's logo file: $1..$4 color its
// lines, a gradient step each.
func greetLogoFile(l []string) string {
	var b strings.Builder
	for i, line := range l {
		fmt.Fprintf(&b, "$%d%s\n", i+1, line)
	}
	return b.String()
}

// fastfetchJSON is the greeting's fastfetch config for title (user@host)
// with the logo in file logoFile (greetLogoFile).
func fastfetchJSON(title string, light bool, logoFile string) string {
	stops := logoStops(light)
	var sep strings.Builder
	for _, c := range gradient(stops, len([]rune(title))) {
		sep.WriteString("\033[" + c.sgr() + "m─")
	}
	sep.WriteString("\033[0m")
	colors := map[string]string{}
	for i, c := range gradient(stops, len(ui.Cup)) {
		colors[fmt.Sprint(i+1)] = c.sgr()
	}
	colors["5"], colors["6"] = stops[2].sgr(), "90" // the week's dots: done, to come
	logo := map[string]any{"type": "file", "source": logoFile, "color": colors,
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

// fastfetchSetup writes the greeting's logos and configs (FastfetchDir)
// for m's user and hostname. The configs differ only in their logo's file:
// a loop writes them around its name, which keeps Setup short.
func fastfetchSetup(m Machine) []string {
	host, _, _ := strings.Cut(m.Hostname, ".") // fastfetch's title: the short name
	title := m.User + "@" + host
	names := make([]string, 0, len(greetLogos))
	for l := range greetLogos {
		names = append(names, l)
	}
	sort.Strings(names)
	lines := []string{`mkdir -p ` + FastfetchDir}
	for _, l := range names {
		lines = append(lines, `printf '%s' `+shq.Quote(greetLogoFile(greetLogos[l]))+` > `+FastfetchDir+`/`+l+`.txt`)
		for u := 1; u <= 7; u++ {
			lines = append(lines, `printf '%s' `+shq.Quote(greetDotsFile(greetLogos[l], u))+` > `+FastfetchDir+`/`+l+`-`+fmt.Sprint(u)+`.txt`)
		}
	}
	const mark = "@LOGO@"
	for _, light := range []bool{false, true} {
		head, tail, _ := strings.Cut(fastfetchJSON(title, light, FastfetchDir+"/"+mark+".txt"), mark)
		suffix := ""
		if light {
			suffix = "-light"
		}
		lines = append(lines, `for l in `+strings.Join(names, " ")+`; do printf '%s%s%s' `+shq.Quote(head)+` "$l" `+
			shq.Quote(tail)+` > `+FastfetchDir+`/"$l"`+suffix+`.jsonc; done`)
	}
	return append(lines, `chmod 644 `+FastfetchDir+`/*`)
}

// fastfetchScript (POSIX sh, for any login shell) greets once per ssh
// session with a terminal, not in tmux. Only interactive shells count:
// RHEL's /etc/bashrc sources profile.d into /dev/null for the bash -c start
// runs before the login shell, which would otherwise eat the greeting.
// The config is the logo of the day's (greetLogoPick) in dir, its logo
// the one with the week's dots (greetDotsFile) when that file is there.
func fastfetchScript(infoFile, themeFile, dir string, userConfigs []string) string {
	q := make([]string, len(userConfigs))
	for i, c := range userConfigs {
		q[i] = `"` + c + `"`
	}
	s := `# vmchamp's login greeting (installed by vmchamp): fastfetch, once per ssh
# session, in vmchamp's colors, unless you have a fastfetch config of your own.
case $- in *i*)
  if [ -n "$SSH_TTY" ] && [ -z "$TMUX" ] && [ -z "$VMCHAMP_GREETED" ] && command -v fastfetch >/dev/null; then
    export VMCHAMP_GREETED=1
    __vmchamp_c=@DIR@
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
      @PICK@
      __vmchamp_f=$__vmchamp_c/$__vmchamp_l-$__vmchamp_n.txt
      if [ ! -r "$__vmchamp_f" ]; then __vmchamp_f=; fi
      __vmchamp_c=$__vmchamp_c/$__vmchamp_l
      if [ "$__vmchamp_t" = light ]; then __vmchamp_c=$__vmchamp_c-light; fi
      __vmchamp_c=$__vmchamp_c.jsonc
      if [ ! -r "$__vmchamp_c" ]; then __vmchamp_c=; fi
    fi
    if [ -z "$__vmchamp_c" ]; then fastfetch
    elif [ -n "$__vmchamp_f" ]; then fastfetch -c "$__vmchamp_c" --file "$__vmchamp_f"
    else fastfetch -c "$__vmchamp_c"; fi
    unset __vmchamp_c __vmchamp_f __vmchamp_t __vmchamp_k __vmchamp_v __vmchamp_l __vmchamp_n
  fi
esac
`
	return strings.NewReplacer(
		"@DIR@", shq.Quote(dir), "@INFO@", shq.Quote(infoFile),
		"@PICK@", strings.ReplaceAll(greetLogoPick("__vmchamp_l", "__vmchamp_n"), "\n", "\n      "),
		"@USER@", strings.Join(q, " "),
		"@FALLBACK@", strings.Join(themeFallback("__vmchamp_t", themeFile), "\n      "),
	).Replace(s)
}

// fastfetchLogin is the greeting's /etc/profile.d script.
var fastfetchLogin = fastfetchScript(InfoFile, ThemeFile, FastfetchDir, fastfetchUserConfigs)
