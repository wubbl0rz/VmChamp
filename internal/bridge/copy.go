package bridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// How long a copy may take: CopyFetchWait to read what to copy (an ssh of
// its own, slow while the machine is busy booting), then CopyClipWait for
// the clipboard command. vmchamp-copy waits longer than both (plan).
const CopyFetchWait, CopyClipWait = 6 * time.Second, 3 * time.Second

var fetchWait, clipWait = CopyFetchWait, CopyClipWait

// copy puts what vmchamp-copy request id wants copied into the host's
// clipboard: read by Config.Fetch, at most MaxCopy bytes of UTF-8. Control
// and format characters, blank letters, lone combining marks (blank) and a
// carriage return outside \r\n (loneCR) are refused; trailing line ends
// are cut (Trim). At most CopyBurst, then CopyRate a second; each is told
// to the user (Config.Notice) unless Config.Clipboard says quiet.
func (s *server) copy(id string) error {
	if s.c.Fetch == nil || s.c.Clipboard == nil {
		return errors.New("this vmchamp copies nothing")
	}
	clip, quiet, err := s.c.Clipboard()
	if err != nil {
		s.log.requestf("not copying: %v", err)
		return err
	}
	// Each read is an ssh: as many as editors started.
	if !s.opens.allow(s.now()) {
		err := errors.New("too many requests, try again in a moment")
		s.log.requestf("dropped copy request %s: %v", id, err)
		return err
	}
	b, err := s.fetch(id)
	if err != nil {
		s.log.requestf("not copying (request %s): %v", id, err)
		return err
	}
	if !utf8.Valid(b) {
		s.log.requestf("not copying (request %s): %d bytes, not UTF-8", id, len(b))
		return errors.New("that is not UTF-8 text")
	}
	if r, at := control(b); at >= 0 {
		s.log.requestf("not copying (request %s): control character %U at byte %d", id, r, at)
		return fmt.Errorf("refused: control character %U at byte %d (only tab and line ends are allowed)", r, at)
	}
	if r, at := format(b); at >= 0 {
		s.log.requestf("not copying (request %s): invisible character %U at byte %d", id, r, at)
		return fmt.Errorf("refused: invisible character %U at byte %d (bidi control, zero-width or line separator)", r, at)
	}
	if r, at := blank(b); at >= 0 {
		s.log.requestf("not copying (request %s): invisible character %U at byte %d", id, r, at)
		return fmt.Errorf("refused: invisible character %U at byte %d (blank letter, or a mark with nothing before it)", r, at)
	}
	b = Trim(b)
	if at := loneCR(b); at >= 0 {
		s.log.requestf("not copying (request %s): a lone carriage return at byte %d", id, at)
		return fmt.Errorf("refused: carriage return without line feed at byte %d (a terminal takes it as Enter)", at)
	}
	// Only what would go into the clipboard counts: a refused text
	// changed nothing.
	if !s.copies.allow(s.now()) {
		err := fmt.Errorf("%w: try again in a moment", ErrCopyRate)
		s.log.requestf("dropped copy request %s: %v", id, err)
		return err
	}
	ctx, cancel := context.WithTimeout(s.fwdCtx, clipWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, clip[0], clip[1:]...)
	cmd.Stdin = bytes.NewReader(b)
	// xclip and wl-copy leave a child that serves the clipboard: it
	// must outlive the bridge, and hold no pipe of ours (Stdout and
	// Stderr stay /dev/null) that Wait would wait for.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		s.log.requestf("%s: %v", clip[0], err)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%s did not finish within %s", filepath.Base(clip[0]), clipWait)
		}
		return fmt.Errorf("%s failed on the host; vmchamp logs --bridge there says why", filepath.Base(clip[0]))
	}
	s.log.requestf("copy request %s: %d bytes into the clipboard with %s", id, len(b), clip[0])
	if s.c.Notice != nil && !quiet {
		// Host-made words only, nothing of the machine's text. Shown
		// after the answer (Run's clipNotes): the copy is done.
		lines := lineCount(b)
		n := func(k int, one, more string) string {
			if k == 1 {
				return "1 " + one
			}
			return fmt.Sprintf("%d %s", k, more)
		}
		title, body := NoticeTitle(s.c.Name, ""), fmt.Sprintf("copied %s, %s to the clipboard (vmchamp-copy)", n(len(b), "byte", "bytes"), n(lines, "line", "lines"))
		select {
		case s.clipNotes <- [2]string{title, body}:
		default:
			s.log.requestf("copy request %s: no notice, %d wait to be shown", id, clipNotesQueue)
		}
	}
	return nil
}

// CheckText is what of b may go into the host's clipboard by vmchamp-copy's
// rules (copy): UTF-8 at most MaxCopy bytes, no control or invisible format
// characters, no blank letters or lone marks, no carriage return outside
// \r\n; the line ends at the end cut (Trim). The desktop's copies take
// the same way.
func CheckText(b []byte) ([]byte, error) {
	switch {
	case len(b) > MaxCopy:
		return nil, fmt.Errorf("too long: at most %d MiB", MaxCopy>>20)
	case !utf8.Valid(b):
		return nil, errors.New("not UTF-8 text")
	}
	if r, at := control(b); at >= 0 {
		return nil, fmt.Errorf("control character %U at byte %d", r, at)
	}
	if r, at := format(b); at >= 0 {
		return nil, fmt.Errorf("invisible character %U at byte %d", r, at)
	}
	if r, at := blank(b); at >= 0 {
		return nil, fmt.Errorf("invisible character %U at byte %d", r, at)
	}
	b = Trim(b)
	if at := loneCR(b); at >= 0 {
		return nil, fmt.Errorf("carriage return without line feed at byte %d", at)
	}
	return b, nil
}

// Copies into the clipboard: CopyBurst at once, then CopyRate a second
// (one every 5 s), counted apart from the editors and forwards: a
// machine cannot swap the clipboard under the user's hands at will
// (audit B1).
const CopyBurst, CopyRate = 3, 0.2

// CopyLimit is CopyBurst and CopyRate for copies that come another way (the desktop's): allow says whether one more may go into the clipboard now.
func CopyLimit() (allow func(now time.Time) bool) { return newLimiter(CopyBurst, CopyRate).allow }

// ErrCopyRate is why a copy over the limit is not taken.
var ErrCopyRate = fmt.Errorf("too many copies, one every %s at most", ui.Dur(time.Duration(float64(time.Second)/CopyRate)))

// format is the first invisible format character in the UTF-8 b, and
// its byte offset; -1: none. Those are Unicode's Cf (the bidi
// embeddings, overrides and isolates U+202A-U+202E and U+2066-U+2069,
// the marks U+200E/U+200F, zero-width space U+200B, word joiner, BOM,
// soft hyphen, …) and the line and paragraph separators U+2028/U+2029:
// a pasted command would show other than it runs (audit B1). The
// joiners U+200C and U+200D stay: emoji and several scripts need them,
// and they change no order.
func format(b []byte) (rune, int) {
	for i, r := range string(b) {
		if isFormat(r) {
			return r, i
		}
	}
	return 0, -1
}

// isFormat tells whether r is one of format's invisible characters.
func isFormat(r rune) bool {
	if r == 0x200C || r == 0x200D {
		return false
	}
	return unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029
}

// blank is the first blank character (ui.Blank) in the UTF-8 b, or a
// combining mark (Unicode M) at the start of b or of a line, with
// nothing to combine with: one there combines with what the terminal
// shows before the paste (the prompt), or with nothing. Its byte offset;
// -1: none. Combining marks after a letter (accents, U+0336's strike
// through) stay.
func blank(b []byte) (rune, int) {
	lineStart := true
	for i, r := range string(b) {
		if ui.Blank(r) || lineStart && unicode.Is(unicode.M, r) {
			return r, i
		}
		lineStart = r == '\n' || r == '\r'
	}
	return 0, -1
}

// loneCR is the byte offset of the first carriage return in b that is
// not part of a \r\n, -1 if none. In a terminal without bracketed paste
// it is Enter, and on the screen it goes back to the start of the line,
// over what was before it: "echo one\rrm -rf x" ran echo one and showed
// as one line (audit VV-3). Old Mac line ends are no reason for it.
func loneCR(b []byte) int {
	for i, c := range b {
		if c == '\r' && (i+1 == len(b) || b[i+1] != '\n') {
			return i
		}
	}
	return -1
}

// lineCount is how many lines b has, for the notification: each \n,
// \r\n or \r ends one (a lone \r is refused before, but counted so all
// the same).
func lineCount(b []byte) int {
	n := 1
	for i, c := range b {
		if c == '\n' && (i == 0 || b[i-1] != '\r') || c == '\r' {
			n++
		}
	}
	return n
}

// Trim is what of b goes into the clipboard: without the line ends at
// its end, so that a paste into a terminal never ends in an Enter
// (echo foo | vmchamp-copy copies foo).
func Trim(b []byte) []byte {
	return bytes.TrimRight(b, "\r\n")
}

// control is the first control character in the UTF-8 b but tab, "\n"
// and "\r", and its byte offset; -1: none. C0, DEL and C1 all go: ESC
// [201~ (or C1's CSI U+009B 201~) pasted into a terminal would end its
// bracketed paste and run what follows. "\r" comes with text from
// Windows (\r\n); alone it is refused (loneCR).
func control(b []byte) (rune, int) {
	for i, r := range string(b) {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return r, i
		}
	}
	return 0, -1
}

// fetch reads what to copy: Config.Fetch's stdout, at most MaxCopy bytes,
// within fetchWait.
func (s *server) fetch(id string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(s.fwdCtx, fetchWait)
	defer cancel()
	argv := s.c.Fetch(id)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stderr = &stderrLog{log: s.log, left: stderrMax}
	cmd.WaitDelay = time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		s.log.requestf("starting %s: %v", argv[0], err)
		return nil, errors.New("cannot start ssh on the host; vmchamp logs --bridge there says why")
	}
	b, _ := io.ReadAll(io.LimitReader(out, MaxCopy+1))
	if len(b) > MaxCopy {
		cmd.Process.Kill()
		cmd.Wait()
		return nil, fmt.Errorf("too long: at most %d MiB", MaxCopy>>20)
	}
	if err := cmd.Wait(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("reading what to copy from the machine took longer than %s", fetchWait)
		}
		return nil, fmt.Errorf("could not read what to copy: %v", err)
	}
	return b, nil
}

// Clipboard is the host's command that puts its stdin into the
// clipboard: wl-copy on Wayland, xclip or xsel on X, pbcopy on macOS.
func Clipboard() ([]string, error) {
	var cands [][]string
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		cands = append(cands, []string{"wl-copy"})
	}
	if os.Getenv("DISPLAY") != "" {
		cands = append(cands, []string{"xclip", "-selection", "clipboard"}, []string{"xsel", "--clipboard", "--input"})
	}
	if runtime.GOOS == "darwin" {
		cands = append(cands, []string{"pbcopy"})
	}
	for _, c := range cands {
		if p, err := exec.LookPath(c[0]); err == nil {
			return append([]string{p}, c[1:]...), nil
		}
	}
	if len(cands) == 0 {
		return nil, errors.New("the host has no display for a clipboard; run vmchamp start in a desktop session")
	}
	return nil, errors.New("the host has no clipboard command: install wl-clipboard, xclip or xsel")
}
