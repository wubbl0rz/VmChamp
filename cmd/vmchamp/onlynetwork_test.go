package main

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/settings"
)

func TestOnlyNetwork(t *testing.T) {
	cur := &settings.Settings{Name: "p", Network: "all", CPUs: 4, Timezone: "UTC"}
	s := *cur
	s.Network, s.Timezone = "internet", "Europe/Berlin"
	if !onlyNetwork(cur, &s) {
		t.Error("network (and the host's timezone) alone: want true")
	}
	s.CPUs = 8
	if onlyNetwork(cur, &s) {
		t.Error("network and cpus: want false")
	}
	if onlyNetwork(nil, &s) {
		t.Error("no saved settings: want false")
	}
}
