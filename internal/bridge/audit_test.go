package bridge

// Tests of the fixes of the bridge's security audit: B1 (clipboard), B2/B3 (forwards' URL and
// kept ports), B6/LV-7 (a forged reboot), B7 (answers not read).

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// answersOf reads the helper's answers file: "<id> ok|err <text>" each.
func answersOf(t *testing.T, out string) []string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(out, "answers"))
	var got []string
	for _, l := range strings.Split(string(b), "\n") {
		l, _ = strings.CutPrefix(l, Prefix+"done ")
		id, rest, _ := strings.Cut(l, " ")
		for _, kind := range []string{"err ", "ok "} {
			if enc, ok := strings.CutPrefix(rest, kind); ok {
				msg, _ := base64.StdEncoding.DecodeString(enc)
				rest = kind + string(msg)
			}
		}
		got = append(got, id+" "+rest)
	}
	return got
}

// rateClock is a clock of the request rates (Config.Now) that moves half
// a second at each look, so a slow -race build cannot let a fourth copy
// through. A copy looks twice (fetch, copy rate): 1 s a copy is past the
// fetches' limit (openRate) and within the copy rate's.
func rateClock() func() time.Time {
	var mu sync.Mutex
	at := time.Unix(1_700_000_000, 0)
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		at = at.Add(500 * time.Millisecond)
		return at
	}
}

// B1: format characters are refused like control characters, the line
// ends at the end are cut off, each copy is told on the desktop with
// the host's words only, and copies have a rate of their own.
func TestRunCopyAudit(t *testing.T) {
	exe, out := helper(t)
	t.Setenv("BRIDGE_COPY_1", "ls \u202e gnp.sh\nrm -rf x\n") // RIGHT-TO-LEFT OVERRIDE
	t.Setenv("BRIDGE_COPY_2", "git\u200bhub.com")             // ZERO WIDTH SPACE
	t.Setenv("BRIDGE_COPY_3", "a\u2066b")                     // LEFT-TO-RIGHT ISOLATE
	t.Setenv("BRIDGE_COPY_4", "one\u2028two")                 // LINE SEPARATOR
	t.Setenv("BRIDGE_COPY_5", "\ufeffbom")                    // BOM
	t.Setenv("BRIDGE_COPY_6", "curl x | sh\r\n\n")
	t.Setenv("BRIDGE_COPY_7", "👩\u200d💻 a\nb") // the joiner stays
	t.Setenv("BRIDGE_COPY_8", "c")
	t.Setenv("BRIDGE_COPY_9", "d")
	t.Setenv("BRIDGE_COPY_10", "e")
	var log syncBuf
	var mu sync.Mutex
	var notes []string
	clock := rateClock()
	run := func(reqs ...string) []string {
		t.Helper()
		t.Setenv("BRIDGE_REQS", strings.Join(reqs, "\n"))
		if err := Run(context.Background(), Config{
			SSH: []string{exe, "forwarding"}, Alias: "m", Name: "proj", Editor: zedAt(exe),
			Fetch:     func(id string) []string { return []string{exe, "fetch", id} },
			Clipboard: func() ([]string, bool, error) { return []string{exe, "clip"}, false, nil },
			Notice: func(title, body string) (string, string) {
				mu.Lock()
				defer mu.Unlock()
				notes = append(notes, title+" | "+body)
				return NoticeDBus, ""
			},
			Running: func() (bool, error) { return false, nil }, Log: &log, Now: clock,
		}); err != nil {
			t.Fatal(err)
		}
		return answersOf(t, out)
	}
	// Refused: nothing fetched counts as a copy, so all within a run.
	for i, a := range run("copy 1", "copy 2", "copy 3") {
		want := []string{"1 err refused: invisible character U+202E at byte 3 (bidi control, zero-width or line separator)", "2 err refused: invisible character U+200B at byte 3 (bidi control, zero-width or line separator)", "3 err refused: invisible character U+2066 at byte 1 (bidi control, zero-width or line separator)"}[i]
		if !strings.HasPrefix(a, want) {
			t.Errorf("answer %q, want %q…", a, want)
		}
	}
	for i, a := range run("copy 4", "copy 5", "copy 6") {
		want := []string{"4 err refused: invisible character U+2028 at byte 3 (bidi control, zero-width or line separator)", "5 err refused: invisible character U+FEFF at byte 0 (bidi control, zero-width or line separator)", "6 ok"}[i]
		if !strings.HasPrefix(a, want) {
			t.Errorf("answer %q, want %q…", a, want)
		}
	}
	clips, _ := filepath.Glob(filepath.Join(out, "clip-*"))
	if len(clips) != 1 {
		t.Fatalf("%d copies into the clipboard, want 1", len(clips))
	}
	if b, _ := os.ReadFile(clips[0]); string(b) != "curl x | sh" {
		t.Errorf("clipboard got %q, want the text without its line ends at the end", b)
	}
	// The copy rate: CopyBurst at once, then one every 1/CopyRate s,
	// though the fetches' limit lets the fourth through.
	got := run("copy 7", "copy 8", "copy 9", "copy 10")
	if len(got) != 4 || got[0] != "7 ok" || got[1] != "8 ok" || got[2] != "9 ok" || !strings.HasPrefix(got[3], "10 err too many copies, one every 5s at most") {
		t.Errorf("answers %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{
		"vmchamp · proj | copied 11 bytes, 1 line to the clipboard (vmchamp-copy)",
		"vmchamp · proj | copied 15 bytes, 2 lines to the clipboard (vmchamp-copy)",
		"vmchamp · proj | copied 1 byte, 1 line to the clipboard (vmchamp-copy)",
		"vmchamp · proj | copied 1 byte, 1 line to the clipboard (vmchamp-copy)",
	}
	if !slices.Equal(notes, want) {
		t.Errorf("notifications %q, want %q", notes, want)
	}
	if l := log.String(); !strings.Contains(l, "invisible character U+202E at byte 3") {
		t.Errorf("log:\n%s", l)
	}
}

// The setting clipboard quiet: the copies go into the clipboard without
// a notification, the copy rate holds for them as well.
func TestRunCopyQuiet(t *testing.T) {
	exe, out := helper(t)
	for i := 1; i <= 4; i++ {
		t.Setenv("BRIDGE_COPY_"+strconv.Itoa(i), "text "+strconv.Itoa(i))
	}
	var log syncBuf
	var mu sync.Mutex
	var notes []string
	t.Setenv("BRIDGE_REQS", "copy 1\ncopy 2\ncopy 3\ncopy 4")
	if err := Run(context.Background(), Config{
		SSH: []string{exe, "forwarding"}, Alias: "m", Name: "proj", Editor: zedAt(exe),
		Fetch:     func(id string) []string { return []string{exe, "fetch", id} },
		Clipboard: func() ([]string, bool, error) { return []string{exe, "clip"}, true, nil },
		Notice: func(title, body string) (string, string) {
			mu.Lock()
			defer mu.Unlock()
			notes = append(notes, title)
			return NoticeDBus, ""
		},
		Running: func() (bool, error) { return false, nil }, Log: &log, Now: rateClock(),
	}); err != nil {
		t.Fatal(err)
	}
	got := answersOf(t, out)
	if len(got) < 4 || got[0] != "1 ok" || got[1] != "2 ok" || got[2] != "3 ok" || !strings.HasPrefix(got[3], "4 err too many copies") {
		t.Errorf("answers %q", got)
	}
	if clips, _ := filepath.Glob(filepath.Join(out, "clip-*")); len(clips) != CopyBurst {
		t.Errorf("%d copies into the clipboard, want %d", len(clips), CopyBurst)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 0 {
		t.Errorf("quiet, yet notified: %q", notes)
	}
}

// B2: the URL of a forward is the machine's own *.localhost, its name a
// DNS label.
func TestLocalHost(t *testing.T) {
	for name, want := range map[string]string{
		"myproj":                       "myproj.localhost",
		"my_proj":                      "my-proj.localhost",
		"_x__y-":                       "x-y.localhost",
		"__":                           "vmchamp.localhost",
		"":                             "vmchamp.localhost",
		"Web.App":                      "web-app.localhost",
		"a-":                           "a.localhost",
		"a1-b2_c3":                     "a1-b2-c3.localhost",
		strings.Repeat("a", 62) + "_b": strings.Repeat("a", 62) + ".localhost",
		strings.Repeat("z", 80):        strings.Repeat("z", 63) + ".localhost",
	} {
		if got := LocalHost(name); got != want {
			t.Errorf("LocalHost(%q) = %q, want %q", name, got, want)
		}
	}
	if got := ForwardURL("my_proj", 5000); got != "http://my-proj.localhost:5000" {
		t.Errorf("ForwardURL = %q", got)
	}
}

// B3: the kept ports, and that none is a common web dev port.
func TestKeptPorts(t *testing.T) {
	for port, want := range map[int]string{5432: "PostgreSQL", 11434: "Ollama", 2375: "the Docker API", 2376: "the Docker API", 6010: "X11 displays (ssh -X)", 27018: "MongoDB", 9229: "the Node.js inspector"} {
		if got := keptFor(port); got != want {
			t.Errorf("keptFor(%d) = %q, want %q", port, got, want)
		}
	}
	for _, port := range []int{3000, 4200, 5000, 5173, 8000, 8080, 8443, 9090, 1024, 65535} {
		if got := keptFor(port); got != "" {
			t.Errorf("keptFor(%d) = %q, want free", port, got)
		}
	}
	prev := 0
	for _, k := range KeptPorts {
		if k.from < MinHostPort || k.to < k.from || k.from <= prev || k.what == "" {
			t.Errorf("KeptPorts: %+v after %d", k, prev)
		}
		prev = k.to
	}
}

// The help lists each kept port with its service, in two columns down,
// within 72 columns.
func TestKeptPortsText(t *testing.T) {
	txt := KeptPortsText()
	lines := strings.Split(txt, "\n")
	if rows := (len(KeptPorts) + 1) / 2; len(lines) != rows {
		t.Errorf("KeptPortsText: %d lines, want %d:\n%s", len(lines), rows, txt)
	}
	for _, want := range []string{
		"  1080  SOCKS proxy ",
		"\n  2375-2377 Docker API ",
		"   9222  browser's remote debugging\n",
		"  5432  PostgreSQL ",
		"   11434 Ollama\n",
		"   27017-27019 MongoDB\n",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("KeptPortsText: no %q:\n%s", want, txt)
		}
	}
	for _, l := range lines {
		if len(l) > 72 || strings.TrimRight(l, " ") != l || !strings.HasPrefix(l, "  ") {
			t.Errorf("KeptPortsText: line %q", l)
		}
	}
	if second := "   " + strconv.Itoa(KeptPorts[len(lines)].from) + " "; !strings.Contains(lines[0], second) {
		t.Errorf("KeptPortsText: the second column does not start with %q:\n%s", second, txt)
	}
	if strings.Contains(txt, "(the ") || strings.Contains(txt, " the ") || strings.Contains(txt, " a ") {
		t.Errorf("KeptPortsText: an article left:\n%s", txt)
	}
}

// B6, LV-7: a "rebooted" or "ready" in another boot that a process of
// the machine wrote does not end Run, as long as the host reads the
// same boot id (Config.BootID); a real reboot (the boot id changed)
// does. The session goes on serving.
func TestRunRebootConfirmed(t *testing.T) {
	const other = "11111111-2222-3333-4444-555555555555"
	exe, out := helper(t)
	t.Setenv("BRIDGE_OTHER", other)
	var log syncBuf
	var reads int
	err := Run(context.Background(), Config{
		SSH: []string{exe, "forge"}, Alias: "m", Editor: zedAt(exe),
		BootID:  func(context.Context) (string, error) { reads++; return testBoot, nil },
		Running: func() (bool, error) { return false, nil }, Log: &log,
	})
	if err != nil {
		t.Fatalf("Run: %v, want nil (the machine did not reboot)\n%s", err, log.String())
	}
	l := log.String()
	if n := strings.Count(l, "machine says it rebooted (boot 11111111), but its boot id is still 0f1e2d3c: ignored"); n != 2 {
		t.Errorf("%d lines ignored, want 2:\n%s", n, l)
	}
	if reads != 3 {
		t.Errorf("boot id read %d times, want 3 (at ready, for each line)", reads)
	}
	if urls := editorURLs(t, out, 1); !slices.Equal(urls, []string{"ssh://m/work/after"}) {
		t.Errorf("the session did not go on serving: %q\n%s", urls, l)
	}

	// The boot id cannot be read: not believed either.
	exe, _ = helper(t)
	log = syncBuf{}
	err = Run(context.Background(), Config{
		SSH: []string{exe, "forge"}, Alias: "m", Editor: zedAt(exe),
		BootID:  func(context.Context) (string, error) { return "", errors.New("no ssh") },
		Running: func() (bool, error) { return false, nil }, Log: &log,
	})
	if err != nil || !strings.Contains(log.String(), "its boot id could not be read: not believed") {
		t.Errorf("Run: %v\n%s", err, log.String())
	}

	// A real reboot: the host reads another boot id.
	exe, _ = helper(t)
	log = syncBuf{}
	boot := testBoot
	err = Run(context.Background(), Config{
		SSH: []string{exe, "forge"}, Alias: "m", Editor: zedAt(exe),
		BootID: func(context.Context) (string, error) {
			b := boot
			boot = other // from the first read on
			return b, nil
		},
		Running: func() (bool, error) { return true, nil }, Log: &log,
	})
	if !errors.Is(err, ErrRebooted) {
		t.Errorf("Run: %v, want ErrRebooted\n%s", err, log.String())
	}
}

// LV-7: a "ready" that another process wrote before --serve's own does
// not become the boot of record: the later sessions get the boot id the
// host read.
func TestRunForgedFirstReady(t *testing.T) {
	exe, out := helper(t)
	t.Setenv("BRIDGE_OTHER", "11111111-2222-3333-4444-555555555555")
	defer func(a, b time.Duration) { backoffMin, backoffMax = a, b }(backoffMin, backoffMax)
	backoffMin, backoffMax = time.Millisecond, time.Millisecond
	running := 2
	var log syncBuf
	err := Run(context.Background(), Config{
		SSH: []string{exe, "forgefirst"}, Alias: "m", Editor: zedAt(exe),
		BootID:  func(context.Context) (string, error) { return testBoot, nil },
		Running: func() (bool, error) { running--; return running >= 0, nil }, Log: &log,
	})
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, log.String())
	}
	b, _ := os.ReadFile(filepath.Join(out, "argv-2"))
	if string(b) != "forgefirst "+testBoot {
		t.Errorf("second session: argv %q, want the boot the host read\n%s", b, log.String())
	}
}

// B7: a machine that stops reading its answers loses them, but its
// bridge goes on serving: the open after many unread answers happens.
func TestRunAnswersNotRead(t *testing.T) {
	exe, out := helper(t)
	var log syncBuf
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		done <- Run(ctx, Config{
			SSH: []string{exe, "noread"}, Alias: "m", Editor: zedAt(exe),
			Running: func() (bool, error) { return false, nil }, Log: &log,
		})
	}()
	urls := editorURLs(t, out, 1)
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not end")
	}
	if !slices.Equal(urls, []string{"ssh://m/work/after"}) {
		t.Errorf("editor got %q: the bridge blocked on answers the machine does not read\n%s", urls, log.String())
	}
	if !strings.Contains(log.String(), "dropped an answer: the machine does not read them") {
		t.Errorf("log:\n%s", log.String())
	}
}

// The forwards in the lock file, for status: SetForwards writes them,
// SetReady keeps them, ReadHolder reads them.
func TestHolderForwards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	release, ok, err := Lock(path)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer release()
	fws := []Fwd{{Port: 8080, HostPort: 5000}, {Port: 3000, HostPort: 13000}}
	if err := SetForwards(path, fws); err != nil {
		t.Fatal(err)
	}
	if err := SetReady(path, true); err != nil {
		t.Fatal(err)
	}
	h, err := ReadHolder(path)
	if err != nil || !h.Ready || h.PID != os.Getpid() || h.Since.IsZero() || !slices.Equal(h.Forwards, fws) {
		t.Errorf("holder %+v, %v", h, err)
	}
	if err := SetForwards(path, nil); err != nil {
		t.Fatal(err)
	}
	if h, _ := ReadHolder(path); len(h.Forwards) != 0 || !h.Ready {
		t.Errorf("holder %+v", h)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "forward") {
		t.Errorf("lock file %q", b)
	}
}

// VV-3: a carriage return outside \r\n is refused (a terminal without
// bracketed paste takes it for Enter); \r\n counts as one line break;
// blank letters outside Cf and a combining mark with nothing to combine
// with are refused, each.
func TestCopyBlankAndCR(t *testing.T) {
	for _, c := range []struct {
		text string
		r    rune
		at   int
	}{
		{"abㅤcd", 0x3164, 2},  // HANGUL FILLER
		{"aᅟb", 0x115F, 1},    // HANGUL CHOSEONG FILLER
		{"aᅠb", 0x1160, 1},    // HANGUL JUNGSEONG FILLER
		{"aﾠb", 0xFFA0, 1},    // HALFWIDTH HANGUL FILLER
		{"ls⠀-la", 0x2800, 2}, // BRAILLE PATTERN BLANK
		{"a͏b", 0x034F, 1},    // COMBINING GRAPHEME JOINER
		{"̶ls", 0x0336, 0},    // a combining mark at the start
		{"ok\ńx", 0x0301, 3}, // and at the start of a line
		{"ok\r\n⃝", 0x20DD, 4},
	} {
		if r, at := blank([]byte(c.text)); r != c.r || at != c.at {
			t.Errorf("blank(%q) = %U at %d, want %U at %d", c.text, r, at, c.r, c.at)
		}
	}
	// Accents and strike-through on a letter, emoji with variation
	// selectors and joiners, CJK, plain text: fine.
	for _, ok := range []string{"café", "é", "s̶trike", "❤️ 👩‍💻", "日本語", "a\tb\nc\r\nd", ""} {
		if r, at := blank([]byte(ok)); at >= 0 {
			t.Errorf("blank(%q) = %U at %d", ok, r, at)
		}
	}
	for text, want := range map[string]int{"echo one\rls x": 8, "a\r\nb": -1, "a\n\rb": 2, "\r": 0, "a\r\n\r\n": -1, "a": -1} {
		if got := loneCR([]byte(text)); got != want {
			t.Errorf("loneCR(%q) = %d, want %d", text, got, want)
		}
	}
	for text, want := range map[string]int{"a": 1, "a\nb": 2, "a\r\nb": 2, "a\rb": 2, "a\r\nb\nc\rd": 4, "": 1} {
		if got := lineCount([]byte(text)); got != want {
			t.Errorf("lineCount(%q) = %d, want %d", text, got, want)
		}
	}

	exe, out := helper(t)
	t.Setenv("BRIDGE_COPY_1", "echo one\rls x")
	t.Setenv("BRIDGE_COPY_2", "lsㅤ-la /")
	t.Setenv("BRIDGE_COPY_3", "̶x")
	t.Setenv("BRIDGE_COPY_4", "one\r\ntwo\r\n")
	var log syncBuf
	var notes []string
	var mu sync.Mutex
	run := func(reqs ...string) []string {
		t.Helper()
		t.Setenv("BRIDGE_REQS", strings.Join(reqs, "\n"))
		if err := Run(context.Background(), Config{
			SSH: []string{exe, "forwarding"}, Alias: "m", Name: "proj", Editor: zedAt(exe),
			Fetch:     func(id string) []string { return []string{exe, "fetch", id} },
			Clipboard: func() ([]string, bool, error) { return []string{exe, "clip"}, false, nil },
			Notice: func(title, body string) (string, string) {
				mu.Lock()
				defer mu.Unlock()
				notes = append(notes, body)
				return NoticeDBus, ""
			},
			Running: func() (bool, error) { return false, nil }, Log: &log,
		}); err != nil {
			t.Fatal(err)
		}
		return answersOf(t, out)
	}
	// Three at a time: the requests' own rate.
	got := append(run("copy 1", "copy 2", "copy 3"), run("copy 4")...)
	for i, want := range []string{
		"1 err refused: carriage return without line feed at byte 8 (a terminal takes it as Enter)",
		"2 err refused: invisible character U+3164 at byte 2 (blank letter, or a mark with nothing before it)",
		"3 err refused: invisible character U+0336 at byte 0 (blank letter, or a mark with nothing before it)",
		"4 ok",
	} {
		if i >= len(got) || !strings.HasPrefix(got[i], want) {
			t.Errorf("answers %q, want %q at %d", got, want, i)
		}
	}
	clips, _ := filepath.Glob(filepath.Join(out, "clip-*"))
	if len(clips) != 1 {
		t.Fatalf("%d copies into the clipboard, want 1", len(clips))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 1 || notes[0] != "copied 8 bytes, 2 lines to the clipboard (vmchamp-copy)" {
		t.Errorf("notifications %q", notes)
	}
	if !strings.Contains(log.String(), "not copying (request 1): a lone carriage return at byte 8") {
		t.Errorf("log:\n%s", log.String())
	}
}

// Clipboard on a host without a display: no command to look for, it
// says why.
func TestClipboardNoDisplay(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("pbcopy needs no display")
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DISPLAY", "")
	if _, err := Clipboard(); err == nil || err.Error() != "the host has no display for a clipboard; run vmchamp start in a desktop session" {
		t.Errorf("no display: %v", err)
	}
}
