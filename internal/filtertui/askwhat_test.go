package filtertui

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/asks"
)

// bigGroups is a global group with more names than the ask dialog
// writes out.
const bigGroups = `group @big
  include a1.example.com
  include a2.example.com
  include a3.example.com
  include a4.example.com
  include a5.example.com
  include a6.example.com
  include a7.example.com
  include a8.example.com
  include a9.example.com
  include a10.example.com
`

// ASK-3: the ask dialog writes the groups out (cut with "and N more")
// and says the ports in words.
func TestAskDialogSpellsOut(t *testing.T) {
	for _, c := range []struct {
		rule string
		want []string
		not  []string
	}{
		{"allow name/https @pypi:@https", []string{"@pypi = pypi.org, files.pythonhosted.org", "@https = port 443", "HTTPS"}, []string{"too wide"}},
		{"allow name/https @big:8443", []string{"a1.example.com", "a8.example.com", "and 2 more", "port 8443"}, []string{"a9.example.com", "too wide"}},
		{"allow name/http *.example.org:@http", []string{"every name under example.org", "@http = port 80", "plain HTTP"}, []string{"too wide"}},
		{"allow ip/tcp @pypi:@allports", []string{"files.pythonhosted.org", "@allports = all ports 1-65535", "every address", "too wide"}, nil},
	} {
		env := &fakeEnv{file: []byte(sample), global: []byte(bigGroups), ask: &asks.Ask{Rule: c.rule, Why: "pip", Asked: now, State: asks.Open}}
		m := newModel(t, env, BlockedPane)
		m, _ = press(m, "enter")
		if !m.achoice.on {
			t.Fatalf("%s: no dialog", c.rule)
		}
		d := strings.Join(strings.Fields(ansiStrip(m.askDialog())), " ")
		for _, w := range c.want {
			if !strings.Contains(d, w) {
				t.Errorf("%s: dialog lacks %q:\n%s", c.rule, w, d)
			}
		}
		for _, w := range c.not {
			if strings.Contains(d, w) {
				t.Errorf("%s: dialog has %q:\n%s", c.rule, w, d)
			}
		}
	}
}

// ASK-3: answering checks the rule again: a wide one is not allowed,
// only denied.
func TestAskWideNotAllowed(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), ask: &asks.Ask{Rule: "allow ip/tcp @pypi:@allports", Why: "pip", Asked: now, State: asks.Open}}
	m := newModel(t, env, BlockedPane)
	n := len(m.items)
	m, _ = press(m, "enter", "enter")
	if len(m.items) != n || len(m.answers) != 0 || !strings.Contains(m.errText, "too wide") {
		t.Fatalf("allowed a wide ask: rules %q, answers %+v, error %q", texts(m), m.answers, m.errText)
	}
	m, _ = press(m, "d")
	if len(m.answers) != 1 || m.answers[0].allow {
		t.Fatalf("deny: answers %+v", m.answers)
	}
}
