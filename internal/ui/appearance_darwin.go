package ui

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// systemLight tells whether macOS's appearance is light: the global
// default AppleInterfaceStyle is "Dark" in dark mode and missing in
// light mode (also with Auto, while it is day).
func systemLight() (light, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "defaults", "read", "-g", "AppleInterfaceStyle").Output()
	return appearanceLight(string(out), err)
}

// appearanceLight reads what `defaults read -g AppleInterfaceStyle`
// gave: "Dark" is dark; the key missing (defaults exits 1) is light;
// anything else (no defaults, a timeout, another value) does not tell.
func appearanceLight(out string, err error) (light, ok bool) {
	var exit *exec.ExitError
	switch {
	case err == nil && strings.TrimSpace(out) == "Dark":
		return false, true
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return true, true
	}
	return false, false
}
