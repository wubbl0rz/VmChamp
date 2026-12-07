package guest

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A timed switch (vmchamp network --for): before its end the record's
// mode with the end and the mode after, in the machine's local time;
// after it the mode after, as if there were no switch. Nothing is
// written at the end: the machine's clock decides.
func TestGatherInfoTimed(t *testing.T) {
	loc := time.Local
	t.Cleanup(func() { time.Local = loc })
	time.Local = time.FixedZone("CET", 3600)
	until := time.Date(2026, 12, 4, 13, 32, 0, 0, time.UTC) // 14:32 CET
	rec := "name=smol\nuser=max\nkind=vm\nkernel=own\nnetwork=internet\nhost_alias=10.0.2.254\nnetwork_until=" +
		strconv.FormatInt(until.Unix(), 10) + "\nnetwork_after=filtered\n"
	old := now
	t.Cleanup(func() { now = old })

	now = func() time.Time { return until.Add(-7 * time.Minute) }
	fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, InfoFile: rec})
	in, err := GatherInfo()
	if err != nil {
		t.Fatal(err)
	}
	n := in.Network
	if n.Mode != "internet" || n.After != "filtered" || n.Until != "2026-12-04T14:32:00+01:00" || n.Rules ||
		!strings.HasPrefix(n.Summary, "internet until 14:32, then filtered by itself") {
		t.Errorf("before the end: %+v", n)
	}
	var b bytes.Buffer
	WriteInfo(&b, in, false, false, false)
	if l := line(b.String(), "network"); l != "network     internet until 14:32, then filtered" {
		t.Errorf("text before the end: %q", l)
	}
	b.Reset()
	WriteInfo(&b, in, false, true, false)
	if !strings.Contains(b.String(), "vmchamp network --for") {
		t.Errorf("verbose text before the end:\n%s", b.String())
	}
	b.Reset()
	WriteInfo(&b, in, true, false, false)
	var j struct {
		Network struct{ Mode, Until, Then string }
	}
	if err := json.Unmarshal(b.Bytes(), &j); err != nil || j.Network.Mode != "internet" || j.Network.Until != n.Until || j.Network.Then != "filtered" {
		t.Errorf("json before the end: %+v %v", j, err)
	}

	now = func() time.Time { return until }
	in, err = GatherInfo()
	if err != nil {
		t.Fatal(err)
	}
	if n := in.Network; n.Mode != "filtered" || n.After != "" || n.Until != "" || !n.Rules || n.HostAlias != "10.0.2.254" {
		t.Errorf("after the end: %+v", n)
	}
	b.Reset()
	WriteInfo(&b, in, false, false, false)
	if l := line(b.String(), "network"); l != "network     filtered · rules (change them on the host: vmchamp filter)" {
		t.Errorf("text after the end: %q", l)
	}
	b.Reset()
	WriteInfo(&b, in, true, false, false)
	if strings.Contains(b.String(), `"until"`) || strings.Contains(b.String(), `"then"`) {
		t.Errorf("json after the end:\n%s", b.String())
	}
}

func TestTimedNetwork(t *testing.T) {
	at := time.Unix(1000, 0)
	for _, c := range []struct {
		mode, until, after string
		wantMode           string
		timed              bool
	}{
		{"internet", "", "", "internet", false},
		{"internet", "2000", "", "internet", false},
		{"internet", "x", "filtered", "internet", false},
		{"internet", "-5", "filtered", "internet", false},
		{"internet", "2000", "filtered", "internet", true},
		{"internet", "1000", "filtered", "filtered", false},
		{"all", "999", "internet", "internet", false},
	} {
		m, u, a := timedNetwork(c.mode, c.until, c.after, at)
		if m != c.wantMode || u.IsZero() == c.timed || (a != "") != c.timed {
			t.Errorf("%+v: %s %v %s", c, m, u, a)
		}
	}
}

// line is the line of s that starts with prefix.
func line(s, prefix string) string {
	for l := range strings.SplitSeq(s, "\n") {
		if strings.HasPrefix(strings.TrimLeft(l, " "), prefix) {
			return strings.TrimLeft(l, " ")
		}
	}
	return ""
}
