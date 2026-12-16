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
// say writes a line to the bridge log. The record takes what a scan found
// only once the user was told (a notice a notification server took) or
// there is nothing to tell: what is still waiting when the bridge stops, or what no
// notice could show, stays new for stop's and start's check.
func watchGit(ctx context.Context, p *project.Project, notice func(title, body string) (way, why string), say func(string, ...any)) {
	path, err := p.GitSeenFile()
	if err != nil || p.Dir == "" {
		return
	}
	scans := make(chan []hostgit.Entry, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		gitNotices(ctx, p.Name, path, scans, notice, say)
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
		// Only the newest scan counts: it is diffed against the record.
		select {
		case <-scans:
		default:
		}
		select {
		case scans <- cur:
		case <-ctx.Done():
		}
	})
	<-done
}

// gitNotices diffs each scan from scans against the record at path and
// shows what is new or changed, at most one notice per gitNoticeEvery (the
// newest scan's diff then); the record takes a scan once a notification
// server took its changes (D-Bus), or it has none.
func gitNotices(ctx context.Context, name, path string, scans <-chan []hostgit.Entry, notice func(title, body string) (way, why string), say func(string, ...any)) {
	var cur []hostgit.Entry
	have, untold := false, ""
	var last time.Time
	var wait <-chan time.Time
	record := func() {
		if err := fsutil.WriteFile(path, hostgit.SeenData(cur), 0o600); err != nil {
			say("recording what is in .git: %v", err)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case cur = <-scans:
			have = true
		case <-wait:
			wait = nil
		}
		if !have || wait != nil {
			continue
		}
		prev, had := hostgit.LoadSeen(path)
		ch := hostgit.Diff(prev, cur)
		if len(ch) == 0 {
			if !had || !hostgit.SameSeen(prev, cur) {
				record() // only gone entries: nothing to tell
			}
			have = false
			continue
		}
		if d := gitNoticeEvery - time.Since(last); !last.IsZero() && d > 0 {
			wait = time.After(d)
			continue
		}
		body := gitNoticeBody(name, ch)
		if body == untold {
			have = false
			continue // no way to tell it before; stop's check will
		}
		way, why := notice(bridge.NoticeTitle(name, ""), body)
		last, have = time.Now(), false
		if why != "" {
			way += " (" + why + ")"
		}
		say("git: %s; notice: %s", body, way)
		if !strings.HasPrefix(way, bridge.NoticeDBus) {
			// Not told for sure (nobody, notify no, over the rate
			// limit, OSC 777 on a pty, which many terminals drop without
			// a word, or osascript, which does not say): the next start's or stop's check says
			// it. Tried again only for news.
			untold = body
			continue
		}
		record()
	}
}

// gitNoticeBody is the notice's text: "NAME wrote FILE KEY (new), ...: git
// on this host would run them; check them before your next git command",
// the list cut to what fits (bridge.MaxNotify).
func gitNoticeBody(name string, ch []hostgit.Change) string {
	tail := ": git on this host would run them; check them before your next git command"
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
