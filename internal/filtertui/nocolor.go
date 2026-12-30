package filtertui

import (
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// keepAttributes keeps reverse, bold and faint with NO_COLOR, which is about
// colours only (no-color.org): termenv takes it for its Ascii profile, which
// drops every attribute, so the cursor row (reverse video) would not show.
// TERM=dumb stays Ascii: such a terminal has no attributes.
func keepAttributes(getenv func(string) string) {
	if getenv("NO_COLOR") != "" && getenv("TERM") != "dumb" && lipgloss.ColorProfile() == termenv.Ascii {
		lipgloss.SetColorProfile(termenv.ANSI)
	}
}
