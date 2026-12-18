package bridge

import (
	"errors"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// NoticeText is what of the text t a notice shows: plain text of one
// line, at most MaxNotify runes ("…" at the end if cut), "" if nothing
// is left. Unlike a copy, which refuses, it takes out and goes on: a
// hook must not fail. Bytes that are not UTF-8 become U+FFFD; control
// characters (C0, DEL, C1, ESC) go, while tab, CR and LF and the line
// and paragraph separators become a space; format characters
// (isFormat) and blank letters (ui.Blank) go, and combining marks at
// the start; runs of white space become one space. So no terminal
// sequence can end early or start in it (OSC 777), and no text hides or
// reorders another.
func NoticeText(t string) string {
	return clip(cleanLine(t), MaxNotify)
}

// NoticeLabel is the label of the notice's title (vmchamp-notify
// --title): as NoticeText, with ";" (OSC 777's field separator) as ",",
// at most MaxLabel runes.
func NoticeLabel(l string) string {
	return clip(strings.ReplaceAll(cleanLine(l), ";", ","), MaxLabel)
}

// NoticeTitle is the title of a notice of machine name: always
// "vmchamp · NAME" first, so no machine passes its notice off as another
// program's, then " · LABEL" (NoticeLabel's) if any.
func NoticeTitle(name, label string) string {
	t := "vmchamp · " + name
	if label != "" {
		t += " · " + label
	}
	return t
}

// MachineNoticeTitle is the title of a notice the machine asked for
// (vmchamp-notify): as NoticeTitle, with " (machine)" after the name, so
// it never looks like one of vmchamp's own (the git warning, a copy).
func MachineNoticeTitle(name, label string) string {
	return NoticeTitle(name+" (machine)", label)
}

// cleanLine is NoticeText without the cut.
func cleanLine(t string) string {
	t = strings.ToValidUTF8(t, "�")
	var b strings.Builder
	space := true // after a space or at the start
	for _, r := range t {
		switch {
		case r == '\t' || r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029 || unicode.IsSpace(r):
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		case unicode.IsControl(r), isFormat(r), ui.Blank(r):
			continue
		case b.Len() == 0 && unicode.Is(unicode.M, r):
			// Nothing to combine with.
			continue
		}
		b.WriteRune(r)
		space = false
	}
	return strings.TrimSuffix(b.String(), " ")
}

// clip cuts t to at most n runes, the last of them "…" if cut.
func clip(t string, n int) string {
	if utf8.RuneCountInString(t) <= n {
		return t
	}
	k := 0
	for i := range t {
		if k == n-1 {
			return strings.TrimSuffix(t[:i], " ") + "…"
		}
		k++
	}
	return t
}

// escapeMarkup escapes what a notification server with body-markup
// reads as markup: no links, images or formatting from the machine.
func escapeMarkup(t string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(t)
}

// osc777 is the terminal sequence of a notice: OSC 777 ; notify ;
// title ; body ST. The texts are NoticeText's, without a control
// character, so nothing ends it early; ";" becomes "," for terminals
// that split all of it at ";". A line break (a question's body has one,
// for the desktop) becomes a space: it would be a control character in
// the sequence.
func osc777(title, body string) string {
	f := func(t string) string {
		return strings.NewReplacer(";", ",", "\r\n", " ", "\n", " ", "\r", " ").Replace(t)
	}
	return "\x1b]777;notify;" + f(title) + ";" + f(body) + "\x1b\\"
}

// notifyEvery is the time between two notices past the burst.
var notifyEvery = time.Duration(float64(time.Second) / NotifyRate)

var errNoticeEmpty = errors.New("the text is empty once control and invisible characters are taken out")

// notify shows the text of notify request req to the user (Config.Notice)
// and is the way it went, for the answer: NoticeOff by the setting,
// NoticeDropped over the rate limit. An error only for a text that is
// empty once filtered.
func (s *server) notify(req Request) (string, error) {
	body := NoticeText(req.Text)
	if body == "" {
		s.log.requestf("notify request %s: the text is empty once filtered", req.ID)
		return "", errNoticeEmpty
	}
	if s.c.NotifyOn != nil {
		on, err := s.c.NotifyOn()
		switch {
		case err != nil:
			s.log.requestf("notify request %s: not shown, %v", req.ID, err)
			return NoticeOff, nil
		case !on:
			s.log.requestf("notify request %s: not shown, notices are off for this project (setting notify)", req.ID)
			return NoticeOff, nil
		}
	}
	if !s.notices.allow(s.now()) {
		if !s.noticesDropping {
			s.log.requestf("notify request %s dropped: more than %d notices at once, then one every %s; dropping more till then", req.ID, NotifyBurst, notifyEvery)
		}
		s.noticesDropping = true
		return NoticeDropped, nil
	}
	s.noticesDropping = false
	if s.c.Notice == nil {
		s.log.requestf("notify request %s: nobody to tell (this vmchamp shows no notices)", req.ID)
		return NoticeNone, nil
	}
	if req.Popup {
		if s.c.Popup == nil {
			s.log.requestf("notify request %s: no popup here (this vmchamp has none), a notice instead", req.ID)
		} else {
			id := req.ID
			way, why := s.c.Popup(NoticeLabel(req.Label), body, func(result string) {
				s.log.requestf("notify request %s: the popup ended: %s", id, result)
			})
			if way == NoticePopup {
				s.log.requestf("notify request %s: %d runes shown by %s", req.ID, utf8.RuneCountInString(body), shownBy(way, runtime.GOOS))
				return way, nil
			}
			s.log.requestf("notify request %s: no popup (%s), a notice instead", req.ID, why)
		}
	}
	way, why := s.c.Notice(MachineNoticeTitle(s.c.Name, NoticeLabel(req.Label)), body)
	if way == NoticeNone {
		s.log.requestf("notify request %s: nobody to tell (%s)", req.ID, why)
	} else {
		s.log.requestf("notify request %s: %d runes shown by %s", req.ID, utf8.RuneCountInString(body), shownBy(way, runtime.GOOS))
	}
	return way, nil
}

// shownBy names way for the log: NoticeDBus is the Notification Center on macOS.
func shownBy(way, goos string) string {
	if way == NoticeDBus && goos == "darwin" {
		return "the Notification Center"
	}
	return way
}
