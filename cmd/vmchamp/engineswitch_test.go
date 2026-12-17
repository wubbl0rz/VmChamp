package main

import (
	"bytes"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// A new machine names its engine once when others answer too, with how to
// switch; alone, it says nothing.
func TestNewEngineNote(t *testing.T) {
	ep := engine.Endpoint{Host: "unix:///d.sock", Source: "docker context desktop-linux", Kind: "docker"}
	sw := func(engine.Endpoint) string { return "docker context use colima" }
	var out bytes.Buffer
	newEngineNote(&out, ep, nil, sw, "vmchamp setup")
	if out.Len() != 0 {
		t.Errorf("alone: %q", out.String())
	}
	others := []engine.Candidate{{Endpoint: engine.Endpoint{Host: "unix:///c.sock", Kind: "docker"}}}
	newEngineNote(&out, ep, others, sw, "vmchamp setup")
	want := "note: the new machine goes to docker at unix:///d.sock, named by docker context desktop-linux; docker at unix:///c.sock answers too\n" +
		"  docker context use colima · for the next new machines; vmchamp setup moves this one\n"
	if engine.OnMac() {
		return // names the apps there (engine.Product)
	}
	if out.String() != want {
		t.Errorf("note:\n%s\nwant:\n%s", out.String(), want)
	}
}
