package check

import (
	"context"
	"os"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// Project is what is wrong with the project of the current directory:
// its settings. It has no
// Briefs: status shows the project above the checks.
func Project(e *Env) Section {
	sec := Section{Title: "project"}
	p := e.Project
	if p == nil {
		sec.Items = []Item{{Status: Info, Label: "project", Brief: "none here"}}
		return sec
	}
	s, settingsIt := settingsItem(p)
	sec.Items = []Item{settingsIt}
	if it, ok := networkItem(s, engine.NetworkOK); ok {
		sec.Items = append(sec.Items, it)
	}
	return sec
}

// networkItem is a Fail if the network mode of s (nil: no settings)
// cannot run here, as start finds it by networkOK (engine.NetworkOK):
// closed without what it needs (engine.ClosedNeeds; a vm's
// vhost-device-vsock).
func networkItem(s *settings.Settings, networkOK func(backend, network string) error) (Item, bool) {
	if s == nil {
		return Item{}, false
	}
	if err := networkOK(s.Backend, s.Network); err != nil {
		return Item{Status: Fail, Label: "network", Detail: engine.ClosedNeeds(s.Backend, false) + ", missing here: start refuses",
			Hint: "use a vmchamp from build.sh, which embeds it, or set VMCHAMP_VSOCKD (see host); or pick another network in vmchamp setup"}, true
	}
	return Item{}, false
}

// settingsItem reads the project's saved settings, nil if there are none
// (or they cannot be read).
func settingsItem(p *project.Project) (*settings.Settings, Item) {
	path, err := p.SettingsFile()
	if err != nil {
		return nil, Item{Status: Warn, Label: "settings", Detail: err.Error()}
	}
	s, err := settings.Load(path)
	switch {
	case err != nil:
		return nil, Item{Status: Fail, Label: "settings", Detail: firstLine(err.Error()), Hint: "vmchamp setup · writes " + path + " anew"}
	case s == nil:
		return nil, Item{Status: Info, Label: "settings"}
	}
	return s, Item{Status: OK, Label: "settings"}
}

// readHead reads at most n bytes from the start of the file at path.
func readHead(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, n)
	k, err := f.Read(b)
	if k > 0 {
		err = nil
	}
	return b[:k], err
}

// firstLine is the first line of s.
func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

// envCtx is e.Ctx, Background if the command left it out.
func envCtx(e *Env) context.Context {
	if e.Ctx != nil {
		return e.Ctx
	}
	return context.Background()
}
