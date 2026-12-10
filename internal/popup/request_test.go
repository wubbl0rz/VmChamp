package popup

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

const goodReq = `{"machine":"myapp","label":"gh-token","text":"May I?",
 "buttons":[{"id":"once","label":"Allow once"},{"id":"deny","label":"Deny"}],"focus":"deny","timeout_sec":30}`

func TestReadRequest(t *testing.T) {
	q, err := ReadRequest(strings.NewReader(goodReq))
	if err != nil {
		t.Fatal(err)
	}
	if q.Machine != "myapp" || len(q.Buttons) != 2 || q.FocusIndex() != 1 || q.Timeout() != 30*time.Second {
		t.Fatalf("got %+v", q)
	}
	if got := q.Title(); got != "vmchamp · myapp · gh-token" {
		t.Errorf("title %q", got)
	}
}

func TestReadRequestRefuses(t *testing.T) {
	btn := `"buttons":[{"id":"ok","label":"OK"}]`
	for name, in := range map[string]string{
		"no machine":     `{"machine":"  ","text":"x",` + btn + `}`,
		"blank machine":  `{"machine":"\u200b\u0007","text":"x",` + btn + `}`,
		"no buttons":     `{"machine":"m","buttons":[]}`,
		"five buttons":   `{"machine":"m","buttons":[{"id":"a","label":"a"},{"id":"b","label":"b"},{"id":"c","label":"c"},{"id":"d","label":"d"},{"id":"e","label":"e"}]}`,
		"bad id":         `{"machine":"m","buttons":[{"id":"Once!","label":"a"}]}`,
		"twice":          `{"machine":"m","buttons":[{"id":"a","label":"a"},{"id":"a","label":"b"}]}`,
		"no label":       `{"machine":"m","buttons":[{"id":"a","label":"\u202e"}]}`,
		"unknown focus":  `{"machine":"m","focus":"x",` + btn + `}`,
		"unknown field":  `{"machine":"m","icon":"x",` + btn + `}`,
		"two values":     `{"machine":"m",` + btn + `}{}`,
		"long timeout":   `{"machine":"m","timeout_sec":3601,` + btn + `}`,
		"minus timeout":  `{"machine":"m","timeout_sec":-1,` + btn + `}`,
		"long text":      `{"machine":"m","text":"` + strings.Repeat("x", MaxText+1) + `",` + btn + `}`,
		"too long input": `{"machine":"m","text":"` + strings.Repeat(" ", MaxRequest) + `",` + btn + `}`,
	} {
		if _, err := ReadRequest(strings.NewReader(in)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestResultJSON(t *testing.T) {
	for r, want := range map[Result]string{
		{Answer: "once"}:        `{"answer":"once"}`,
		{Closed: ClosedTimeout}: `{"answer":"","closed":"timeout"}`,
		{Closed: ClosedEscape}:  `{"answer":"","closed":"escape"}`,
		{Closed: ClosedWindow}:  `{"answer":"","closed":"window"}`,
	} {
		b, _ := json.Marshal(r)
		if string(b) != want {
			t.Errorf("%+v: %s, want %s", r, b, want)
		}
	}
}

func TestParagraphs(t *testing.T) {
	for in, want := range map[string][]string{
		"one line":                       {"one line"},
		"a\nb":                           {"a", "b"},
		"\n\n a \t b \n\n\n\nc\n\n":      {"a b", "", "c"},
		"x\r\ny":                         {"x", "y"},
		"esc\x1b[31mred\x07":             {"esc[31mred"},
		"rtl\u202eevil\u202c ok":         {"rtlevil ok"},
		"zero\u200bwidth\ufeff":          {"zerowidth"},
		"\u0301mark first":               {"mark first"},
		"bad \xff utf8":                  {"bad � utf8"},
		"c1\u0085next":                   {"c1 next"},
		"blank\u3164hangul\u2800braille": {"blankhangulbraille"},
		"line\u2028sep":                  {"line", "sep"},
		"":                               nil,
	} {
		if got := Paragraphs(in); !reflect.DeepEqual(got, want) {
			t.Errorf("Paragraphs(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLine(t *testing.T) {
	if got := Line("a\nb  c", 10); got != "a b c" {
		t.Errorf("%q", got)
	}
	if got := Line("abcdefghij", 5); got != "abcd…" {
		t.Errorf("%q", got)
	}
}
