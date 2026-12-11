package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/filtertui"
)

// vmchamp filter blocked, vmchamp-info filter blocked and the filter
// view show the same blocks for one record and no rules file, while the
// new file's template suggests (off) the rules of their groups: the
// view showed none (blockedfix 2026-12-11).
func TestBlockedSameEverywhere(t *testing.T) {
	now := time.Now()
	p := blockedProject(t, []blocks.Event{
		{Time: now.Add(-3 * time.Second), Kind: "dns", Name: "mise-versions.jdx.dev"},
		{Time: now.Add(-2 * time.Second), Kind: "dns", Name: "github.com"},
		{Time: now.Add(-time.Second), Kind: "icmp", Addr: "1.1.1.1"},
	})
	want := []string{"mise-versions.jdx.dev", "github.com", "1.1.1.1"}
	ctx := context.Background()

	var cli bytes.Buffer
	if err := filterBlocked(ctx, p, &cli, blockedOpts{}); err != nil {
		t.Fatal(err)
	}
	v, err := netBlockedView(ctx, p, now)
	if err != nil {
		t.Fatal(err)
	}
	info := map[string]bool{}
	for _, b := range v.Targets {
		info[b.Target] = b.AllowedBy == nil
	}

	src, _ := blockedSourceOf(ctx, p)
	st, _, err := src.state(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tpl := egress.Template(egress.TemplateInfo{Groups: egress.ShippedGroups(distroGroups(), ""), Suggest: []egress.Suggestion{
		{Rule: "allow name/https @mise:@https"}, {Rule: "allow name/https @github:@https"},
	}})
	m, err := filtertui.New(filtertui.Config{Name: p.Name, Mode: "filtered", Running: true, Template: tpl,
		Fixed: fixedSources(nil), Focus: filtertui.BlockedPane, Now: func() time.Time { return now }}, &tuiEnv{p: p, st: st})
	if err != nil {
		t.Fatal(err)
	}
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	view := mm.View()

	for _, w := range want {
		if !strings.Contains(cli.String(), w) {
			t.Errorf("vmchamp filter blocked: no %s\n%s", w, cli.String())
		}
		if !info[w] {
			t.Errorf("vmchamp-info filter blocked: no %s refused: %+v", w, v.Targets)
		}
		if !strings.Contains(view, w) {
			t.Errorf("filter view: no %s\n%s", w, view)
		}
	}
}
