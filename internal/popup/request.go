// Package popup is vmchamp's own question window: a machine's question
// with a few buttons, drawn on an X11 display (also one forwarded over
// ssh -Y), with a text field if asked (Input). `vmchamp internal popup`
// runs it; vmchamp hands it a Request on stdin and reads the Result from
// stdout.
//
// It draws with the X core protocol and XRender: the glyphs of an
// embedded font are rasterised here and sent once, so a change (a button
// under the pointer, a key) costs the display a few hundred bytes, not a
// picture of the window.
package popup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits of a Request.
const (
	MaxRequest  = 16 << 10 // bytes of JSON
	MaxName     = 40       // runes of Machine and Label
	MaxText     = 2000     // runes of Text
	MaxButtons  = 4
	MaxButton   = 24  // runes of a button's label
	MaxTextLine = 12  // lines of Text the window shows
	MaxInput    = 512 // runes the user may type into the Input
)

// DefaultTimeout is how long a window waits for an answer when the
// Request names none; MaxTimeout the longest it may name.
const (
	DefaultTimeout = 5 * time.Minute
	MaxTimeout     = time.Hour
)

// Request is what vmchamp asks: Machine and Label make the frame (the
// host's own words), Text is the machine's (shown as its quote), Buttons
// the answers.
type Request struct {
	Machine string   `json:"machine"`
	Label   string   `json:"label,omitempty"`
	Text    string   `json:"text"`
	Buttons []Button `json:"buttons"`
	// Focus is the id of the button that has the keyboard first (Enter
	// presses it); "": the first.
	Focus string `json:"focus,omitempty"`
	// TimeoutSec: 0 is DefaultTimeout.
	TimeoutSec int `json:"timeout_sec,omitempty"`
	// Input, if set, is a field for the user to type into, above the
	// buttons; it has the keyboard first. A button's Result carries what
	// was typed.
	Input *Input `json:"input,omitempty"`
}

// Input is a text field: Hidden shows each rune typed as a dot (the
// typed glyphs never go to the display); Placeholder is shown, muted,
// while it is empty.
type Input struct {
	Hidden      bool   `json:"hidden,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
}

// Button is one answer: ID goes back in the Result, Label is shown.
type Button struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Result is the answer: the ID of the button pressed, else Closed says
// why there is none. Text is what the user typed into the Input (only
// with an Answer).
type Result struct {
	Answer string `json:"answer"`
	Closed string `json:"closed,omitempty"`
	Text   string `json:"text,omitempty"`
}

// Why a window closed without an answer.
const (
	ClosedWindow  = "window"  // the window manager's close
	ClosedEscape  = "escape"  // the Escape key
	ClosedTimeout = "timeout" // nobody answered in time
)

var idRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,19}$`)

// ReadRequest reads one Request as JSON from r (at most MaxRequest
// bytes, no unknown fields) and checks it.
func ReadRequest(r io.Reader) (Request, error) {
	var q Request
	b, err := io.ReadAll(io.LimitReader(r, MaxRequest+1))
	if err != nil {
		return q, err
	}
	if len(b) > MaxRequest {
		return q, fmt.Errorf("request longer than %d bytes", MaxRequest)
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	if err := d.Decode(&q); err != nil {
		return q, fmt.Errorf("request: %w", err)
	}
	if d.More() {
		return q, errors.New("request: more than one JSON value")
	}
	return q, q.Check()
}

// Check says what is wrong with q, nil if nothing.
func (q Request) Check() error {
	if Line(q.Machine, MaxName) == "" {
		return errors.New("request: no machine")
	}
	if utf8.RuneCountInString(q.Text) > MaxText {
		return fmt.Errorf("request: text longer than %d characters", MaxText)
	}
	if len(q.Buttons) == 0 || len(q.Buttons) > MaxButtons {
		return fmt.Errorf("request: %d buttons, want 1 to %d", len(q.Buttons), MaxButtons)
	}
	seen := map[string]bool{}
	for _, b := range q.Buttons {
		if !idRE.MatchString(b.ID) {
			return fmt.Errorf("request: button id %q: want a-z, 0-9 and -, at most 20", b.ID)
		}
		if seen[b.ID] {
			return fmt.Errorf("request: button id %q twice", b.ID)
		}
		seen[b.ID] = true
		if Line(b.Label, MaxButton) == "" {
			return fmt.Errorf("request: button %q has no label", b.ID)
		}
	}
	if q.Focus != "" && !seen[q.Focus] {
		return fmt.Errorf("request: focus %q is no button", q.Focus)
	}
	if q.Input != nil && utf8.RuneCountInString(q.Input.Placeholder) > MaxText {
		return fmt.Errorf("request: placeholder longer than %d characters", MaxText)
	}
	if q.TimeoutSec < 0 || time.Duration(q.TimeoutSec)*time.Second > MaxTimeout {
		return fmt.Errorf("request: timeout_sec %d out of 0..%d", q.TimeoutSec, int(MaxTimeout/time.Second))
	}
	return nil
}

// Timeout is how long the window waits.
func (q Request) Timeout() time.Duration {
	if q.TimeoutSec == 0 {
		return DefaultTimeout
	}
	return time.Duration(q.TimeoutSec) * time.Second
}

// FocusIndex is the index of the button that has the keyboard first.
func (q Request) FocusIndex() int {
	for i, b := range q.Buttons {
		if b.ID == q.Focus {
			return i
		}
	}
	return 0
}

// Title is the window's title: always "vmchamp · MACHINE" first (no
// machine passes its window off as another program's), then " · LABEL".
func (q Request) Title() string {
	t := "vmchamp · " + Line(q.Machine, MaxName)
	if l := Line(q.Label, MaxName); l != "" {
		t += " · " + l
	}
	return t
}

// Line is s as one line of plain text of at most n runes ("…" at the end
// if cut): see Paragraphs; line breaks become spaces.
func Line(s string, n int) string {
	return clip(strings.Join(Paragraphs(s), " "), n)
}

// Paragraphs is s as plain text, one string per line: bytes that are not
// UTF-8 become U+FFFD; control characters (C0, DEL, C1), format
// characters (bidi controls, zero width ones) and other blank runes go;
// tabs and other spaces become one space; blank lines at the start and
// the end go, and runs of blank lines become one. So no text hides,
// reorders or overdraws another.
func Paragraphs(s string) []string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", " ", "\n", " ", "\n").Replace(s)
	var out []string
	blank := false
	for _, l := range strings.Split(s, "\n") {
		var b strings.Builder
		space := true
		for _, r := range l {
			switch {
			case unicode.IsSpace(r):
				if !space {
					b.WriteByte(' ')
				}
				space = true
				continue
			case unicode.IsControl(r), unicode.Is(unicode.Cf, r), blankRune(r):
				continue
			case b.Len() == 0 && unicode.Is(unicode.M, r):
				continue
			}
			b.WriteRune(r)
			space = false
		}
		t := strings.TrimSuffix(b.String(), " ")
		if t == "" {
			blank = len(out) > 0
			continue
		}
		if blank {
			out = append(out, "")
			blank = false
		}
		out = append(out, t)
	}
	return out
}

// blankRune: runes that draw nothing but are neither spaces nor format
// characters.
func blankRune(r rune) bool {
	switch r {
	case 0x115F, 0x1160, 0x3164, 0xFFA0, 0x2800, 0x180E, 0xFFFC:
		return true
	}
	return unicode.In(r, unicode.Co, unicode.Cs) || (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF)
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
