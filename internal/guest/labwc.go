package guest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The feature labwc's session: labwc (a small wlroots compositor, the
// look of the IceWM desktop) on the GPU screen, through the same unit
// and helper as Plasma (vmchamp-plasma@USER, ExecStart: internal guest
// plasma session --labwc). Its configuration is written new at each
// start into the runtime dir (Labwc), nothing into the home; a
// ~/.config/labwc of the user's own wins whole.

// LabwcFeature is the feature's name.
const LabwcFeature = "labwc"

// labwcSessionArg is the session's argument for labwc with vmchamp's
// configuration.
const labwcSessionArg = "--labwc"

// labwcDir is the configuration's dir in the runtime dir.
const labwcDir = "vmchamp-labwc"

// labwcTerminal is the terminal the menu, Super+Return and the start
// open (in /work if there is one). @D is the config dir.
const labwcTerminal = `sh -c 'cd /work 2>/dev/null || cd; exec foot -c @D/foot.ini'`

// Labwc writes labwc's configuration into dir: the theme in the IceWM
// desktop's colours, the menu, the keys, the wallpaper (swaybg), a bar
// with the windows and a clock (waybar), and the terminal's and the
// launcher's colours.
func Labwc(dir, wallpaper string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	term := strings.ReplaceAll(labwcTerminal, "@D", dir)
	files := map[string]string{
		"rc.xml":           labwcRC(term),
		"menu.xml":         labwcMenu(term, dir),
		"themerc-override": labwcTheme,
		"autostart":        labwcAutostart(dir, wallpaper, term),
		"foot.ini":         footINI,
		"fuzzel.ini":       fuzzelINI,
		"waybar.jsonc":     waybarConfig,
		"waybar.css":       waybarCSS,
	}
	for name, s := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// xmlAttr escapes s for an XML attribute in double quotes.
func xmlAttr(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

func labwcRC(term string) string {
	return `<?xml version="1.0"?>
<labwc_config>
  <core><gap>0</gap></core>
  <theme>
    <titlebar><layout>icon:iconify,max,close</layout><showTitle>yes</showTitle></titlebar>
    <cornerRadius>0</cornerRadius>
    <font place="ActiveWindow" name="DejaVu Sans" size="10" weight="bold" />
    <font place="InactiveWindow" name="DejaVu Sans" size="10" />
    <font place="MenuItem" name="DejaVu Sans" size="10" />
    <font place="OnScreenDisplay" name="DejaVu Sans" size="10" />
  </theme>
  <desktops number="4" />
  <keyboard>
    <default />
    <keybind key="W-Return"><action name="Execute" command="` + xmlAttr(term) + `" /></keybind>
    <keybind key="W-d"><action name="Execute" command="fuzzel" /></keybind>
    <keybind key="W-1"><action name="GoToDesktop" to="1" /></keybind>
    <keybind key="W-2"><action name="GoToDesktop" to="2" /></keybind>
    <keybind key="W-3"><action name="GoToDesktop" to="3" /></keybind>
    <keybind key="W-4"><action name="GoToDesktop" to="4" /></keybind>
  </keyboard>
</labwc_config>
`
}

func labwcMenu(term, dir string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<openbox_menu>
  <menu id="root-menu" label="">
    <item label="Terminal"><action name="Execute" command="` + xmlAttr(term) + `" /></item>
    <item label="Programs"><action name="Execute" command="` + xmlAttr("fuzzel --config "+dir+"/fuzzel.ini") + `" /></item>
    <separator />
    <menu id="client-list-combined-menu" label="Windows" />
    <separator />
    <item label="Reconfigure"><action name="Reconfigure" /></item>
    <item label="Log out"><action name="Exit" /></item>
  </menu>
</openbox_menu>
`
}

// labwcTheme is openbox-style theme settings over labwc's own theme, in
// the colours of the IceWM desktop (icewm.go).
var labwcTheme = fmt.Sprintf(`border.width: 2
window.titlebar.padding.height: 4
window.active.border.color: %s
window.inactive.border.color: %s
window.active.title.bg.color: %s
window.inactive.title.bg.color: %s
window.active.label.text.color: %s
window.inactive.label.text.color: %s
window.label.text.justify: center
window.active.button.unpressed.image.color: %s
window.inactive.button.unpressed.image.color: %s
window.button.hover.bg.color: %s
menu.border.color: %s
menu.items.bg.color: %s
menu.items.text.color: %s
menu.items.active.bg.color: %s
menu.items.active.text.color: %s
menu.separator.color: %s
osd.bg.color: %s
osd.border.color: %s
osd.label.text.color: %s
`, iceLine, iceButton, iceTitle, icePanel, iceText, iceDim,
	iceText, iceDim, iceGold,
	iceLine, icePanel, iceText, iceTitle, iceGold, iceLine,
	icePanel, iceLine, iceText)

func labwcAutostart(dir, wallpaper, term string) string {
	var b strings.Builder
	b.WriteString("# vmchamp's labwc session: wallpaper, bar, a terminal\n")
	if wallpaper != "" {
		fmt.Fprintf(&b, "swaybg -c '%s' -m fill -i '%s' >/dev/null 2>&1 &\n", iceBG, wallpaper)
	} else {
		fmt.Fprintf(&b, "swaybg -c '%s' >/dev/null 2>&1 &\n", iceBG)
	}
	fmt.Fprintf(&b, "waybar -c '%s/waybar.jsonc' -s '%s/waybar.css' >/dev/null 2>&1 &\n", dir, dir)
	fmt.Fprintf(&b, "%s >/dev/null 2>&1 &\n", term)
	return b.String()
}

var footINI = fmt.Sprintf(`font=DejaVu Sans Mono:size=11
[scrollback]
lines=10000
[colors-dark]
background=%s
foreground=%s
cursor=%s %s
`, strings.TrimPrefix(icePanel, "#"), strings.TrimPrefix(iceText, "#"), strings.TrimPrefix(iceBG, "#"), strings.TrimPrefix(iceGold, "#"))

var fuzzelINI = fmt.Sprintf(`[main]
font=DejaVu Sans:size=11
terminal=foot
[colors]
background=%sff
text=%sff
match=%sff
selection=%sff
selection-text=%sff
selection-match=%sff
border=%sff
`, strings.TrimPrefix(icePanel, "#"), strings.TrimPrefix(iceText, "#"), strings.TrimPrefix(iceGold, "#"),
	strings.TrimPrefix(iceTitle, "#"), strings.TrimPrefix(iceGold, "#"), strings.TrimPrefix(iceGreen, "#"), strings.TrimPrefix(iceLine, "#"))

// waybarConfig: a bar at the bottom like IceWM's task bar: the
// desktops, the windows, the clock.
const waybarConfig = `{
  "layer": "top",
  "position": "bottom",
  "height": 28,
  "spacing": 4,
  "modules-left": ["wlr/taskbar"],
  "modules-right": ["clock"],
  "wlr/taskbar": { "format": "{title:.30}", "on-click": "activate", "on-click-middle": "close", "tooltip": false },
  "clock": { "format": "{:%H:%M}", "tooltip-format": "{:%A, %d %B %Y}" }
}
`

var waybarCSS = fmt.Sprintf(`* { font-family: "DejaVu Sans"; font-size: 13px; border: none; border-radius: 0; min-height: 0; }
window#waybar { background: %s; color: %s; border-top: 1px solid %s; }
#taskbar button { color: %s; background: %s; padding: 0 8px; margin: 3px 2px; }
#taskbar button.active { color: %s; background: %s; font-weight: bold; }
#taskbar button:hover { color: %s; background: %s; }
#clock { color: %s; font-family: "DejaVu Sans Mono"; padding: 0 10px; }
`, icePanel, iceText, iceLine, iceDim, iceButton, iceGold, iceTitle, iceBG, iceGold, iceGreen)
