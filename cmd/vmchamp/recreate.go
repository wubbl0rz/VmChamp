package main

// start --recreate (and scratch --recreate) rebuilds this project's machine
// on the newest base, with its features reinstalled in a fresh layer (fresh
// packages even with unchanged manifests). Home, /work and settings stay;
// the base and other projects are untouched. A running machine is refused,
// so start never pulls it from under a user.

import (
	"fmt"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

type recreatePlan struct {
	replace bool     // an old machine goes
	layer   bool     // the features are installed anew, in a new layer
	kept    []string // what stays, by the machine's paths: /work, the home
}

// planRecreate plans for p's machine m (nil: none); a running m is an
// error saying how to stop it first.
func planRecreate(p *project.Project, m *engine.Machine, features []string) (recreatePlan, error) {
	if m != nil && m.Alive() {
		stop, start := recreateCommands(p)
		return recreatePlan{}, fmt.Errorf("%s is %s: --recreate replaces only a stopped machine\n  %s", p.Name, m.State, ui.Cyan(stop+" && "+start))
	}
	r := recreatePlan{replace: m != nil, layer: len(features) > 0}
	if p.Dir != "" {
		r.kept = append(r.kept, "/work")
	}
	r.kept = append(r.kept, p.VMHome())
	return r, nil
}

// recreateCommands are the commands to stop and recreate p's machine, for
// the current directory's project, another one (by dir) or a scratch one.
func recreateCommands(p *project.Project) (stop, start string) {
	switch {
	case p.Dir == "":
		return "vmchamp stop" + machineOpt(p.Name), "vmchamp scratch --recreate" + machineOpt(p.Name)
	case otherProject(p) != "":
		return "vmchamp stop" + machineOpt(p.Dir), "vmchamp start --recreate" + machineOpt(p.Dir)
	}
	return "vmchamp stop", "vmchamp start --recreate"
}

// result is start --recreate's line before start's own "ready":
// "recreated NAME · features installed anew · kept /work and /home/u".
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
