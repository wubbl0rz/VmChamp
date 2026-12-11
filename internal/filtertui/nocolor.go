package filtertui

import (
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// keepAttributes keeps reverse, bold and faint with NO_COLOR: termenv
// takes NO_COLOR for its Ascii profile, which drops every attribute,
// so the cursor row (reverse video) did not show. NO_COLOR is about
// colours only (no-color.org); the view colours nothing itself then
// (colour). TERM=dumb stays Ascii: such a terminal has no attributes.
func keepAttributes(getenv func(string) string) {
	if getenv("NO_COLOR") != "" && getenv("TERM") != "dumb" && lipgloss.ColorProfile() == termenv.Ascii {
		lipgloss.SetColorProfile(termenv.ANSI)
	}
}
