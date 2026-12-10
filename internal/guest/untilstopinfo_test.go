package guest

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// A switch until the machine stops: the mode with "until stop" and the
// mode of the next start; network_after equal to the mode, or none, is
// no such switch.
func TestGatherInfoUntilStop(t *testing.T) {
	rec := "name=smol\nuser=max\nkind=vm\nkernel=own\nnetwork=internet\nhost_alias=10.0.2.254\nnetwork_after=filtered\n"
	fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, InfoFile: rec})
	in, err := GatherInfo()
	if err != nil {
		t.Fatal(err)
	}
	n := in.Network
	if n.Mode != "internet" || n.After != "filtered" || !n.UntilStop || n.Rules ||
		!strings.HasPrefix(n.Summary, "internet until the machine stops, then filtered") {
		t.Errorf("until stop: %+v", n)
	}
	var b bytes.Buffer
	WriteInfo(&b, in, false, false, false)
	if l := line(b.String(), "network"); l != "network     internet until stop, then filtered" {
		t.Errorf("text: %q", l)
	}
	b.Reset()
	WriteInfo(&b, in, false, true, false)
	if !strings.Contains(b.String(), "vmchamp setup network=internet-until-stop") {
		t.Errorf("verbose text:\n%s", b.String())
	}
	b.Reset()
	WriteInfo(&b, in, true, false, false)
	var j struct {
		Network struct {
			Mode      string
			UntilStop bool `json:"until_stop"`
			Then      string
		}
	}
	if err := json.Unmarshal(b.Bytes(), &j); err != nil || j.Network.Mode != "internet" || !j.Network.UntilStop || j.Network.Then != "filtered" {
		t.Errorf("json: %+v %v", j, err)
	}

	for _, rec := range []string{
		"name=smol\nuser=max\nkind=vm\nkernel=own\nnetwork=internet\n",
		"name=smol\nuser=max\nkind=vm\nkernel=own\nnetwork=internet\nnetwork_after=internet\n",
	} {
		fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, InfoFile: rec})
		in, err := GatherInfo()
		if err != nil {
			t.Fatal(err)
		}
		if n := in.Network; n.Mode != "internet" || n.UntilStop || n.After != "" {
			t.Errorf("%q: %+v", rec, n)
		}
		b.Reset()
		WriteInfo(&b, in, true, false, false)
		if strings.Contains(b.String(), `"until_stop"`) || strings.Contains(b.String(), `"then"`) {
			t.Errorf("json without:\n%s", b.String())
		}
	}
}

// line is s's line that starts with prefix (spaces before it dropped).
func line(s, prefix string) string {
	for l := range strings.SplitSeq(s, "\n") {
		if strings.HasPrefix(strings.TrimLeft(l, " "), prefix) {
			return strings.TrimLeft(l, " ")
		}
	}
	return ""
}
