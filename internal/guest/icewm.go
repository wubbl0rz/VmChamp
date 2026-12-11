package guest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// IceWM writes the desktop's IceWM configuration (vmchamp internal
// desktop) into dir, which the session names in ICEWM_PRIVCFG: nothing
// in the home. The theme "vmchamp" is dark, in the colors of the xterm
// and the wallpaper (vmchamp's gold, the mascot's green), its title
// buttons and the start button (three bars) drawn here; the preferences
// set the wallpaper (icewmbg covers
// the screen with it and fits it anew on a resize), workspaces 1-4 on
// Super+1-4, and a lean start menu: a terminal in /work.
func IceWM(dir, wallpaper string) error {
	files := map[string]string{
		"preferences":                  iceWMPreferences(wallpaper),
		"theme":                        `Theme="vmchamp/default.theme"` + "\n",
		"menu":                         iceWMTerminal,
		"toolbar":                      iceWMTerminal,
		"themes/vmchamp/default.theme": iceWMTheme,
	}
	for _, kind := range []string{"close", "maximize", "minimize", "restore"} {
		files["themes/vmchamp/"+kind+"A.xpm"] = iceWMButton(kind, iceActive)
		files["themes/vmchamp/"+kind+"I.xpm"] = iceWMButton(kind, iceInactive)
		files["themes/vmchamp/"+kind+"O.xpm"] = iceWMButton(kind, iceHover[kind == "close"])
	}
	files["themes/vmchamp/taskbar/start.xpm"] = iceWMStart()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// iceWMStart is the start button's picture: three bars, the menu's
// sign, in the text's color on the task bar (transparent around). IceWM's
// own logos (Debian 2.1, Linux, IceWM) are light banners of old.
func iceWMStart() string {
	const w, h = 20, 20
	var b strings.Builder
	fmt.Fprintf(&b, "/* XPM */\nstatic char *start[] = {\n\"%d %d 2 1\",\n\". c None\",\n\"# c %s\",\n", w, h, iceText)
	for y := range h {
		row := strings.Repeat(".", w)
		// Bars of 2 pixels at 5, 9, 13; 3 pixels in from either side.
		if y == 5 || y == 6 || y == 9 || y == 10 || y == 13 || y == 14 {
			row = "..." + strings.Repeat("#", w-6) + "..."
		}
		sep := ","
		if y == h-1 {
			sep = ""
		}
		fmt.Fprintf(&b, "%q%s\n", row, sep)
	}
	b.WriteString("};\n")
	return b.String()
}

// The colors: those of the xterm (plan's desktopResources) and of
// ui.LogoStops' gold, the mascot's green.
const (
	iceBG     = "#0d1117"
	icePanel  = "#161b22"
	iceTitle  = "#1f2630"
	iceLine   = "#30363d"
	iceText   = "#c9d1d9"
	iceDim    = "#6e7681"
	iceGold   = "#fcd23c"
	iceGreen  = "#7dd97f"
	iceButton = "#21262d"
)

const iceWMTerminal = `prog Terminal xterm sh -c "cd /work 2>/dev/null || cd; exec xterm"` + "\n"

func iceWMPreferences(wallpaper string) string {
	var b strings.Builder
	if wallpaper != "" {
		// Not centered, scaled: covers the screen, the aspect kept.
		fmt.Fprintf(&b, "DesktopBackgroundImage=%q\nDesktopBackgroundCenter=0\nDesktopBackgroundScaled=1\n", wallpaper)
	}
	fmt.Fprintf(&b, "DesktopBackgroundColor=%q\n", iceBG)
	b.WriteString(`TaskBarShowCPUStatus=0
TaskBarShowMEMStatus=0
TaskBarShowNetStatus=0
TaskBarShowMailboxStatus=0
TaskBarShowAPMStatus=0
TaskBarShowShowDesktopButton=0
TaskBarShowWindowListMenu=0
PagerShowPreview=0
PagerShowWindowIcons=0
WorkspaceNames=" 1 ", " 2 ", " 3 ", " 4 "
TimeFormat="%H:%M"
ShowMoveSizeStatus=0
TaskbarButtonWidthDivisor=8
ShowSettingsMenu=0
ShowFocusModeMenu=0
ShowThemesMenu=0
ShowLogoutMenu=0
ShowHelp=0
ShowAbout=0
ShowRun=0
ShowProgramsMenu=0
TerminalCommand="xterm"
`)
	for i := 1; i <= 4; i++ {
		fmt.Fprintf(&b, "KeySysWorkspace%d=\"Super+%d\"\nKeySysWorkspace%dTakeWin=\"Super+Shift+%d\"\n", i, i, i, i)
	}
	return b.String()
}

// iceWMTheme is the theme without pictures but the title buttons: flat,
// so the borders are even all round.
var iceWMTheme = `ThemeDescription="vmchamp: dark, gold and green"
ThemeAuthor="vmchamp"
Look=flat
TitleBarHeight=` + fmt.Sprint(iceButtonSize) + `
TitleBarCentered=1
BorderSizeX=2
BorderSizeY=2
DlgBorderSizeX=2
DlgBorderSizeY=2
TitleButtonsLeft=""
TitleButtonsRight="xmi"
TitleButtonsSupported="xmi"
RolloverButtonsSupported=1
MenuIconSize=16
TitleFontNameXft="DejaVu Sans:size=10:bold"
MenuFontNameXft="DejaVu Sans:size=10"
StatusFontNameXft="DejaVu Sans Mono:size=10"
NormalTaskBarFontNameXft="DejaVu Sans:size=10"
ActiveTaskBarFontNameXft="DejaVu Sans:size=10:bold"
ToolButtonFontNameXft="DejaVu Sans:size=10"
NormalWorkspaceFontNameXft="DejaVu Sans:size=10"
ActiveWorkspaceFontNameXft="DejaVu Sans:size=10:bold"
NormalButtonFontNameXft="DejaVu Sans:size=10"
ActiveButtonFontNameXft="DejaVu Sans:size=10:bold"
ClockFontNameXft="DejaVu Sans Mono:size=10"
LabelFontNameXft="DejaVu Sans:size=10"
ListBoxFontNameXft="DejaVu Sans:size=10"
InputFontNameXft="DejaVu Sans Mono:size=10"
ToolTipFontNameXft="DejaVu Sans:size=10"
QuickSwitchFontNameXft="DejaVu Sans:size=11"
TaskBarClockLeds=0
ColorActiveBorder="` + iceLine + `"
ColorNormalBorder="` + iceButton + `"
ColorActiveTitleBar="` + iceTitle + `"
ColorNormalTitleBar="` + icePanel + `"
ColorActiveTitleBarShadow="` + iceTitle + `"
ColorNormalTitleBarShadow="` + icePanel + `"
ColorActiveTitleBarText="` + iceGold + `"
ColorNormalTitleBarText="#8b949e"
ColorNormalTitleButton="` + iceTitle + `"
ColorNormalTitleButtonText="` + iceText + `"
ColorNormalButton="` + iceButton + `"
ColorNormalButtonText="` + iceText + `"
ColorActiveButton="` + iceLine + `"
ColorActiveButtonText="` + iceGold + `"
ColorToolButton="` + icePanel + `"
ColorToolButtonText="` + iceText + `"
ColorNormalMenu="` + icePanel + `"
ColorNormalMenuItemText="` + iceText + `"
ColorActiveMenuItem="` + iceLine + `"
ColorActiveMenuItemText="` + iceGold + `"
ColorDisabledMenuItemText="` + iceDim + `"
ColorDisabledMenuItemShadow="` + icePanel + `"
ColorDefaultTaskBar="` + iceBG + `"
ColorNormalTaskBarApp="` + icePanel + `"
ColorNormalTaskBarAppText="` + iceText + `"
ColorActiveTaskBarApp="` + iceLine + `"
ColorActiveTaskBarAppText="` + iceGold + `"
ColorMinimizedTaskBarApp="` + iceBG + `"
ColorMinimizedTaskBarAppText="` + iceDim + `"
ColorInvisibleTaskBarApp="` + iceBG + `"
ColorInvisibleTaskBarAppText="` + iceDim + `"
ColorNormalWorkspaceButton="` + icePanel + `"
ColorNormalWorkspaceButtonText="#8b949e"
ColorActiveWorkspaceButton="` + iceGreen + `"
ColorActiveWorkspaceButtonText="` + iceBG + `"
ColorClock="` + iceBG + `"
ColorClockText="` + iceGold + `"
ColorLabel="` + icePanel + `"
ColorLabelText="` + iceText + `"
ColorDialog="` + icePanel + `"
ColorInput="` + iceBG + `"
ColorInputText="` + iceText + `"
ColorInputSelection="` + iceGold + `"
ColorInputSelectionText="` + iceBG + `"
ColorListBox="` + iceBG + `"
ColorListBoxText="` + iceText + `"
ColorListBoxSelection="` + iceGold + `"
ColorListBoxSelectionText="` + iceBG + `"
ColorScrollBar="` + icePanel + `"
ColorScrollBarSlider="` + iceLine + `"
ColorScrollBarButton="` + iceButton + `"
ColorScrollBarArrow="` + iceText + `"
ColorScrollBarButtonArrow="` + iceText + `"
ColorScrollBarInactiveArrow="` + iceDim + `"
ColorToolTip="` + iceTitle + `"
ColorToolTipText="` + iceText + `"
ColorQuickSwitch="` + icePanel + `"
ColorQuickSwitchText="` + iceText + `"
ColorQuickSwitchActive="` + iceGold + `"
ColorQuickSwitchBorder="` + iceLine + `"
ColorMoveSizeStatus="` + icePanel + `"
ColorMoveSizeStatusText="` + iceGold + `"
`

// iceButtonSize is a title button's width and height: the title bar's.
const iceButtonSize = 26

// A title button's colors: background, glyph.
type iceColors struct{ bg, fg string }

var (
	iceActive   = iceColors{iceTitle, iceText}
	iceInactive = iceColors{icePanel, iceDim}
	icePressed  = iceColors{iceLine, iceGold}
	// Under the mouse: close lights up in gold, the others' glyph does.
	iceHover = map[bool]iceColors{true: {iceGold, iceBG}, false: {iceLine, iceGold}}
)

// iceWMButton is a title button as an XPM: IceWM wants it twice, one
// above the other, as it is and pressed.
func iceWMButton(kind string, c iceColors) string {
	s := iceButtonSize
	rows := append(iceGlyph(kind), iceGlyph(kind)...)
	var b strings.Builder
	fmt.Fprintf(&b, "/* XPM */\nstatic char *%s[] = {\n\"%d %d 4 1\",\n", kind, s, 2*s)
	fmt.Fprintf(&b, "\"a c %s\",\n\"b c %s\",\n\"c c %s\",\n\"d c %s\",\n", c.bg, c.fg, icePressed.bg, icePressed.fg)
	for y, row := range rows {
		line := strings.Map(func(r rune) rune {
			switch {
			case y >= s && r == '.':
				return 'c'
			case y >= s:
				return 'd'
			case r == '.':
				return 'a'
			}
			return 'b'
		}, row)
		sep := ","
		if y == len(rows)-1 {
			sep = ""
		}
		fmt.Fprintf(&b, "%q%s\n", line, sep)
	}
	b.WriteString("};\n")
	return b.String()
}

// iceGlyph draws a button's glyph: rows of '.' (background) and '#'.
func iceGlyph(kind string) []string {
	s := iceButtonSize
	px := make([][]byte, s)
	for y := range px {
		px[y] = []byte(strings.Repeat(".", s))
	}
	dot := func(x, y int) {
		if x >= 0 && x < s && y >= 0 && y < s {
			px[y][x] = '#'
		}
	}
	a, z := 8, s-9 // the glyph's box
	switch kind {
	case "close":
		for i := 0; i <= z-a; i++ {
			for t := range 2 {
				dot(a+i+t, a+i)
				dot(z-i+t, a+i)
			}
		}
	case "maximize":
		for i := a; i <= z; i++ {
			dot(i, a)
			dot(i, a+1)
			dot(i, z)
			dot(a, i)
			dot(z, i)
		}
	case "minimize":
		for i := a; i <= z; i++ {
			dot(i, z)
			dot(i, z-1)
		}
	case "restore":
		const o = 3
		for i := a + o; i <= z; i++ {
			dot(i, a)
			dot(z, i-o)
		}
		for i := a; i <= z-o; i++ {
			dot(i, a+o)
			dot(i, a+o+1)
			dot(i, z)
			dot(a, i+o)
			dot(z-o, i+o)
		}
	}
	rows := make([]string, s)
	for y := range px {
		rows[y] = string(px[y])
	}
	return rows
}
