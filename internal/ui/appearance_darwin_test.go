package ui

import (
	"errors"
	"os/exec"
	"testing"
)

// "Dark" is dark, the key missing (exit 1) is light; anything else does
// not tell.
func TestAppearanceLight(t *testing.T) {
	exit1 := exec.Command("sh", "-c", "exit 1").Run()
	exit2 := exec.Command("sh", "-c", "exit 2").Run()
	for _, c := range []struct {
		name      string
		out       string
		err       error
		light, ok bool
	}{
		{"dark", "Dark\n", nil, false, true},
		{"missing", "", exit1, true, true},
		{"other value", "Light\n", nil, false, false},
		{"other exit", "", exit2, false, false},
		{"no defaults", "", errors.New("exec: not found"), false, false},
	} {
		if l, ok := appearanceLight(c.out, c.err); l != c.light || ok != c.ok {
			t.Errorf("%s: %v %v, want %v %v", c.name, l, ok, c.light, c.ok)
		}
	}
}

// On a Mac, defaults always tells: dark or light.
func TestSystemLightTells(t *testing.T) {
	if _, ok := systemLight(); !ok {
		t.Error("macOS's appearance not read")
	}
}
