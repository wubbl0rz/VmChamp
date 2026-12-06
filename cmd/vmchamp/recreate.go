package main

// start --recreate (and scratch --recreate): this project's machine
// anew, on the newest base there is, its features installed anew in a
// layer of their own (fresh packages, even with the manifests as they
// were). The home and /work stay, so do the settings; the base and other
// projects' machines and layers are not touched. A running machine is
// refused: start never takes one away from under whoever works in it.

import (
	"fmt"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// recreatePlan is what start --recreate does with a project's machine.
type recreatePlan struct {
	replace bool     // an old machine goes
	layer   bool     // the features are installed anew, in a new layer
	kept    []string // what stays, by the machine's paths: /work, the home
}

// planRecreate is the recreatePlan of p's machine m (nil: there is none)
// with features (the project's); a running m is an error that says how
// to stop it first.
func planRecreate(p *project.Project, m *engine.Machine, features []string) (recreatePlan, error) {
	if m != nil && m.Running() {
		stop, start := recreateCommands(p)
		return recreatePlan{}, fmt.Errorf("%s is running: --recreate replaces only a stopped machine\n  %s", p.Name, ui.Cyan(stop+" && "+start))
	}
	r := recreatePlan{replace: m != nil, layer: len(features) > 0}
	if p.Dir != "" {
		r.kept = append(r.kept, "/work")
	}
	r.kept = append(r.kept, p.VMHome())
	return r, nil
}

// recreateCommands are the commands that stop p's machine and recreate
// it: of the current directory's project, another project's (its dir),
// a scratch machine's (its name).
func recreateCommands(p *project.Project) (stop, start string) {
	switch {
	case p.Dir == "":
		return "vmchamp stop " + p.Name, "vmchamp scratch --recreate " + p.Name
	case otherProject(p) != "":
		return "vmchamp stop " + p.Dir, "vmchamp start --recreate " + p.Dir
	}
	return "vmchamp stop", "vmchamp start --recreate"
}

// result is the line start --recreate leaves for p's machine, before
// start's own "ready": "recreated NAME · features installed anew ·
// kept /work and /home/u".
func (r recreatePlan) result(name string) string {
	verb := "recreated"
	if !r.replace {
		verb = "created"
	}
	var aside []string
	if r.layer {
		aside = append(aside, "features installed anew")
	}
	if r.replace && len(r.kept) > 0 {
		aside = append(aside, "kept "+strings.Join(r.kept, " and "))
	}
	line := verb + " " + ui.Bold(name)
	if len(aside) > 0 {
		line += " " + ui.Dim("· "+strings.Join(aside, " · "))
	}
	return line
}
