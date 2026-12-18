package bridge

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// A notify request: text, label or -, id; each part checked.
func TestParseNotify(t *testing.T) {
	for _, tc := range []struct {
		line, text, label, id string
	}{
		{"notify " + b64("build done") + " - 12", "build done", "", "12"},
		{"notify " + b64("x") + " " + b64("claude") + " 3", "x", "claude", "3"},
		{"notify " + b64(strings.Repeat("é", MaxNotifyIn/2)) + " " + b64(strings.Repeat("l", MaxLabelIn)) + " 1", strings.Repeat("é", MaxNotifyIn/2), strings.Repeat("l", MaxLabelIn), "1"},
	} {
		req, err := Parse(Prefix + tc.line)
		if err != nil || req.Op != "notify" || req.Text != tc.text || req.Label != tc.label || req.ID != tc.id {
			t.Errorf("%.60q: %+v %v", tc.line, req, err)
		}
	}
	for _, line := range []string{
		"notify " + b64("x") + " -",                                  // no id
		"notify " + b64("x") + " 1",                                  // no label
		"notify " + b64("x") + " - 1 2",                              // more
		"notify " + b64("x") + " - x",                                // bad id
		"notify " + b64("x") + " - 12345678901",                      // id too long
		"notify " + b64("x")[:3] + " - 1",                            // bad padding
		"notify " + b64("x") + "\r - 1",                              // \r inside base64
		"notify " + b64("x") + " -- 1",                               // a label of "--"
		"notify " + b64("x") + " " + b64("x") + "* 1",                // bad base64 label
		"notify " + b64(strings.Repeat("y", MaxNotifyIn+1)) + " - 1", // too long
		"notify " + b64("x") + " " + b64(strings.Repeat("l", MaxLabelIn+1)) + " 1",
		"notify  - 1x",
	} {
		if req, err := Parse(Prefix + line); err == nil {
			t.Errorf("%.60q: taken as %+v", line, req)
		}
	}
	// popup after the id asks for the host's window; nothing else may
	// follow.
	if req, err := Parse(Prefix + "notify " + b64("x") + " - 7 popup"); err != nil || !req.Popup || req.ID != "7" || req.Text != "x" {
		t.Errorf("popup: %+v %v", req, err)
	}
	if req, _ := Parse(Prefix + "notify " + b64("x") + " - 7"); req.Popup {
		t.Error("popup without asking")
	}
	for _, line := range []string{
		"notify " + b64("x") + " - 7 popupx",
		"notify " + b64("x") + " - 7 popup x",
		"notify " + b64("x") + " - popup",
		"notify " + b64("x") + " - 7 Popup",
	} {
		if req, err := Parse(Prefix + line); err == nil {
			t.Errorf("%q: taken as %+v", line, req)
		}
	}
	// The longest request fits a line.
	if n := len(Prefix + "notify " + b64(strings.Repeat("y", MaxNotifyIn)) + " " + b64(strings.Repeat("l", MaxLabelIn)) + " 1234567890 popup\n"); n > MaxLine {
		t.Errorf("the longest notify request is %d bytes, more than MaxLine", n)
	}
}

// The text of a notice: plain, one line, no control, format or blank
// characters, white space collapsed, at most MaxNotify runes.
func TestNoticeText(t *testing.T) {
	for in, want := range map[string]string{
		"build done":                        "build done",
		"  a\tb\r\nc\n\n d  ":               "a b c d",
		"\x1b]777;notify;evil;x\x1b\\ next": "]777;notify;evil;x\\ next",
		"bel\x07 st\u009c c1\u0085 del\x7f": "bel st c1 del",
		"ls \u202e gnp.sh":                  "ls gnp.sh",
		"git\u200bhub \ufeffbom \u2066x":    "github bom x",
		"a\u2028b\u2029c":                   "a b c",
		"\u3164\u2800\u034fblank":           "blank",
		"\u0301start":                       "start",
		"e\u0301 stays":                     "e\u0301 stays",
		"👩\u200d💻 joiner":                   "👩\u200d💻 joiner",
		"bad \xff\xfe utf8":                 "bad \ufffd utf8",
		"<b>bold</b> & <a href='x'>":        "<b>bold</b> & <a href='x'>",
		"\x00\x01\x1b":                      "",
		" \t\n ":                            "",
	} {
		if got := NoticeText(in); got != want {
			t.Errorf("NoticeText(%q) = %q, want %q", in, got, want)
		}
	}
	long := NoticeText(strings.Repeat("ab ", 300))
	if n := utf8.RuneCountInString(long); n != MaxNotify || !strings.HasSuffix(long, "…") {
		t.Errorf("long: %d runes, %q", n, long)
	}
	if got := NoticeText(strings.Repeat("ä", MaxNotify)); got != strings.Repeat("ä", MaxNotify) {
		t.Errorf("exactly MaxNotify runes cut: %q", got)
	}
	for _, r := range NoticeText("x\x1b\x07\u009b\u009c\r\n\t") {
		if r < 0x20 || r >= 0x7f && r < 0xa0 {
			t.Errorf("control character %U left", r)
		}
	}
}

// The title: always vmchamp · NAME first, then the label, filtered, ";"
// as ",", at most MaxLabel runes.
func TestNoticeTitle(t *testing.T) {
	if got := NoticeTitle("proj", ""); got != "vmchamp · proj" {
		t.Errorf("no label: %q", got)
	}
	if got := NoticeTitle("proj", NoticeLabel("claude;x\x1b[31m\n")); got != "vmchamp · proj · claude,x[31m" {
		t.Errorf("label: %q", got)
	}
	l := NoticeLabel(strings.Repeat("Firefox ", 20))
	if n := utf8.RuneCountInString(l); n != MaxLabel || !strings.HasSuffix(l, "…") {
		t.Errorf("long label: %d runes, %q", n, l)
	}
	if got := osc777("vmchamp · p", "a;b"); got != "\x1b]777;notify;vmchamp · p;a,b\x1b\\" {
		t.Errorf("osc777: %q", got)
	}
	// A line break of the body is a space in the sequence, never a control character.
	if got := osc777("p · sign with k", "allow with:\nvmchamp-confirm cloud-fox"); got != "\x1b]777;notify;p · sign with k;allow with: vmchamp-confirm cloud-fox\x1b\\" {
		t.Errorf("osc777 with a line break = %q", got)
	}
	if got := escapeMarkup("<a href=\"x\">&amp;</a>"); got != "&lt;a href=\"x\"&gt;&amp;amp;&lt;/a&gt;" {
		t.Errorf("escapeMarkup: %q", got)
	}
}

// The bridge answers a notify request with the way; the title is the
// host's, the text filtered; the setting turns them off; past
// NotifyBurst they are dropped (one log line); an empty text is an
// error; without Notice nobody is told.
func TestRunNotify(t *testing.T) {
	exe, out := helper(t)
	type note struct{ title, body string }
	var mu sync.Mutex
	var notes []note
	on, onErr := true, error(nil)
	var log syncBuf
	run := func(notice bool, reqs ...string) []string {
		t.Helper()
		t.Setenv("BRIDGE_REQS", strings.Join(reqs, "\n"))
		c := Config{
			SSH: []string{exe, "forwarding"}, Alias: "m", Name: "proj", Editor: zedAt(exe),
			NotifyOn: func() (bool, error) { return on, onErr },
			Running:  func() (bool, error) { return false, nil }, Log: &log, Now: rateClock(),
		}
		if notice {
			c.Notice = func(title, body string) (string, string) {
				mu.Lock()
				defer mu.Unlock()
				notes = append(notes, note{title, body})
				return NoticePty + " /dev/pts/7", ""
			}
		}
		if err := Run(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		return answersOf(t, out)
	}
	got := run(true, "notify "+b64("done\x1b]0;x\x07 \u202eok")+" "+b64("claude;\x1b[1m")+" 1",
		"notify "+b64(" \x1b ")+" - 2")
	want := []string{"1 ok pty /dev/pts/7", "2 err the text is empty once control and invisible characters are taken out"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("answers %q, want %q", got, want)
	}
	if len(notes) != 1 || notes[0] != (note{"vmchamp · proj (machine) · claude,[1m", "done]0;x ok"}) {
		t.Errorf("notes %q", notes)
	}

	// The rate: NotifyBurst, then one every 5 s (the clock moves 0.5 s
	// a request): the 6th to 11th are dropped, the 12th not (0.1 a
	// request, in floating point).
	notes = nil
	var reqs []string
	for i := range 12 {
		reqs = append(reqs, "notify "+b64("n")+" - "+strconv.Itoa(i+1))
	}
	got = run(true, reqs...)
	for i, a := range got {
		w := "ok pty /dev/pts/7"
		if i >= NotifyBurst && i < 11 {
			w = "ok " + NoticeDropped
		}
		if !strings.HasSuffix(a, " "+w) {
			t.Errorf("request %d: %q, want …%s", i, a, w)
		}
	}
	if len(got) != 12 || len(notes) != 6 {
		t.Errorf("%d answers, %d notices, want 12 and 6", len(got), len(notes))
	}
	if n := strings.Count(log.String(), "dropping more till then"); n != 1 {
		t.Errorf("%d log lines on drops, want 1:\n%s", n, log.String())
	}

	// Off by the setting, or settings that do not read: nothing shown.
	notes = nil
	on = false
	if got := run(true, "notify "+b64("x")+" - 1"); len(got) != 1 || got[0] != "1 ok off" {
		t.Errorf("off: %q", got)
	}
	on, onErr = true, errors.New("bad settings")
	if got := run(true, "notify "+b64("x")+" - 1"); len(got) != 1 || got[0] != "1 ok off" {
		t.Errorf("settings error: %q", got)
	}
	if len(notes) != 0 {
		t.Errorf("shown while off: %q", notes)
	}
	onErr = nil
	if got := run(false, "notify "+b64("x")+" - 1"); len(got) != 1 || got[0] != "1 ok none" {
		t.Errorf("no Notice: %q", got)
	}
}

// A notify request with popup: the host's window if it shows (no notice
// then), else a notice; the setting and the rate as for a notice; what
// the user did goes to the log.
func TestRunNotifyPopup(t *testing.T) {
	exe, out := helper(t)
	type call struct{ label, body string }
	var mu sync.Mutex
	var pops []call
	notices := 0
	popWay := NoticePopup
	on := true
	var log syncBuf
	run := func(popup bool, reqs ...string) []string {
		t.Helper()
		t.Setenv("BRIDGE_REQS", strings.Join(reqs, "\n"))
		c := Config{
			SSH: []string{exe, "forwarding"}, Alias: "m", Name: "proj", Editor: zedAt(exe),
			NotifyOn: func() (bool, error) { return on, nil },
			Running:  func() (bool, error) { return false, nil }, Log: &log, Now: rateClock(),
			Notice: func(title, body string) (string, string) {
				mu.Lock()
				defer mu.Unlock()
				notices++
				return NoticeDBus, ""
			},
		}
		if popup {
			c.Popup = func(label, body string, done func(string)) (string, string) {
				mu.Lock()
				defer mu.Unlock()
				pops = append(pops, call{label, body})
				if popWay != NoticePopup {
					return NoticeNone, "no X display"
				}
				done("the user pressed ok")
				return NoticePopup, ""
			}
		}
		if err := Run(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		return answersOf(t, out)
	}
	got := run(true, "notify "+b64("build \x1b[1mdone")+" "+b64("ci")+" 1 popup", "notify "+b64("plain")+" - 2")
	if strings.Join(got, "|") != "1 ok popup|2 ok dbus" {
		t.Errorf("answers %q", got)
	}
	if len(pops) != 1 || pops[0] != (call{"ci", "build [1mdone"}) || notices != 1 {
		t.Errorf("popups %q, %d notices", pops, notices)
	}
	if !strings.Contains(log.String(), "notify request 1: the popup ended: the user pressed ok") {
		t.Errorf("log:\n%s", log.String())
	}

	// No window: a notice, and the log says why.
	pops, notices, popWay = nil, 0, NoticeNone
	if got := run(true, "notify "+b64("x")+" - 3 popup"); strings.Join(got, "|") != "3 ok dbus" || len(pops) != 1 || notices != 1 {
		t.Errorf("fallback: %q, %d popups, %d notices", got, len(pops), notices)
	}
	if !strings.Contains(log.String(), "notify request 3: no popup (no X display), a notice instead") {
		t.Errorf("log:\n%s", log.String())
	}
	// No popup in this vmchamp: a notice.
	pops, notices = nil, 0
	if got := run(false, "notify "+b64("x")+" - 4 popup"); strings.Join(got, "|") != "4 ok dbus" || notices != 1 {
		t.Errorf("no Popup: %q, %d notices", got, notices)
	}
	// Off by the setting: no window either.
	pops, on = nil, false
	if got := run(true, "notify "+b64("x")+" - 5 popup"); strings.Join(got, "|") != "5 ok off" || len(pops) != 0 {
		t.Errorf("off: %q, %d popups", got, len(pops))
	}
}

// The log names the Notification Center on macOS, the wire word elsewhere.
func TestShownBy(t *testing.T) {
	if got := shownBy(NoticeDBus, "darwin"); got != "the Notification Center" {
		t.Errorf("darwin: %q", got)
	}
	if got := shownBy(NoticeDBus, "linux"); got != NoticeDBus {
		t.Errorf("linux: %q", got)
	}
}
