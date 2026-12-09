package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/hostgit"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// While a machine that mounts the project runs, its bridge watches the
// project's .git (hostgit.Watch: inotify, else a rescan every 30 s) and
// tells the user at once of entries that are new or changed, on the
// desktop (bridge.Desktop: D-Bus, else OSC 777 on the user's host login
// terminal), never in the machine's ssh session, whose screen the machine
// controls. The record is gitCheck's, so start and stop do not tell it
// again.

// gitNoticeEvery is the least time between two of the watch's notices;
// what changes meanwhile goes into the next one.
var gitNoticeEvery = 10 * time.Second

// bridgeGitNotice is how the bridge shows the watch's notices; tests
// replace it.
var bridgeGitNotice = func() func(title, body string) (way, why string) {
	return bridge.NewDesktop().Notice
}

// watchGit runs until ctx ends. notice shows a notice (bridge.Desktop's);
// say writes a line to the bridge log.
func watchGit(ctx context.Context, p *project.Project, notice func(title, body string) (way, why string), say func(string, ...any)) {
	path, err := p.GitSeenFile()
	if err != nil || p.Dir == "" {
		return
	}
	news := make(chan []hostgit.Change, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		gitNotices(ctx, p.Name, news, notice, say)
	}()
	failed := ""
	hostgit.Watch(ctx, p.Dir, func(cur []hostgit.Entry, err error) {
		if err != nil {
			if err.Error() != failed {
				say("checking %s/.git: %v", p.Dir, err)
			}
			failed = err.Error()
			return
		}
		failed = ""
		prev, had := hostgit.LoadSeen(path)
		ch := hostgit.Diff(prev, cur)
		if !had || !hostgit.SameSeen(prev, cur) {
			if err := fsutil.WriteFile(path, hostgit.SeenData(cur), 0o600); err != nil {
				say("recording what is in .git: %v", err)
			}
		}
		if len(ch) > 0 {
			select {
			case news <- ch:
			case <-ctx.Done():
			}
		}
	})
	<-done
}

// gitNotices shows what comes from news, at most one notice per
// gitNoticeEvery, merging what comes meanwhile.
func gitNotices(ctx context.Context, name string, news <-chan []hostgit.Change, notice func(title, body string) (way, why string), say func(string, ...any)) {
	var pending []hostgit.Change
	var last time.Time
	var wait <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case ch := <-news:
			pending = mergeChanges(pending, ch)
		case <-wait:
			wait = nil
		}
		if len(pending) == 0 || wait != nil {
			continue
		}
		if d := gitNoticeEvery - time.Since(last); !last.IsZero() && d > 0 {
			wait = time.After(d)
			continue
		}
		body := gitNoticeBody(name, pending)
		way, why := notice(bridge.NoticeTitle(name, ""), body)
		if why != "" {
			way += " (" + why + ")"
		}
		say("git: %s; notice: %s", body, way)
		pending, last = nil, time.Now()
	}
}

// mergeChanges adds ch to pending: one per entry, new stays new.
func mergeChanges(pending, ch []hostgit.Change) []hostgit.Change {
	for _, c := range ch {
		found := false
		for i, p := range pending {
			if p.ID() == c.ID() {
				pending[i].Entry, pending[i].New = c.Entry, p.New || c.New
				found = true
			}
		}
		if !found {
			pending = append(pending, c)
		}
	}
	return pending
}

// gitNoticeBody is the notice's text: "NAME wrote FILE KEY (new), ...: git
// on this host would run them — check before your next git", the list cut
// to what fits (bridge.MaxNotify).
func gitNoticeBody(name string, ch []hostgit.Change) string {
	tail := ": git on this host would run them — check before your next git"
	var items []string
	for _, c := range ch {
		tag := " (changed)"
		if c.New {
			tag = " (new)"
		}
		items = append(items, ui.Clean(c.Name())+tag)
	}
	for k := len(items); k >= 1; k-- {
		list := strings.Join(items[:k], ", ")
		if k < len(items) {
			list += fmt.Sprintf(" and %d more", len(items)-k)
		}
		if b := name + " wrote " + list + tail; len([]rune(b)) <= bridge.MaxNotify || k == 1 {
			return bridge.NoticeText(b)
		}
	}
	return bridge.NoticeText(name + " wrote .git" + tail)
}
