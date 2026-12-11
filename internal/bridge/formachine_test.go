package bridge

// B8 of the bridge's security audit: texts the bridge sends to
// the machine name no host path and not the host user.

import (
	"context"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func TestForMachine(t *testing.T) {
	home, name := "/home/alice", "alice"
	for in, want := range map[string]string{
		"cannot start zed: fork/exec /home/alice/.local/bin/zed: permission denied": "cannot start zed: fork/exec " + HostPath + ": permission denied",
		"the global groups (/home/alice/.config/vmchamp/groups) has errors":         "the global groups (" + HostPath + ") has errors",
		"/srv/proj/.vmchamp/rules:3: bad":                                           HostPath + ":3: bad",
		"open ~/.config/x: no such file":                                            "open " + HostPath + ": no such file",
		"reading \"/var/tmp/x y\"":                                                  "reading \"" + HostPath + " y\"",
		"alice's settings, not malice":                                              "<user>'s settings, not malice",
		"line 2: allow name/https example.com:@https: no such group":                "line 2: allow name/https example.com:@https: no such group",
		"rule 1 (allow ip/tcp 10.0.0.0/8:@https) refused https://a.test/x":          "rule 1 (allow ip/tcp 10.0.0.0/8:@https) refused https://a.test/x",
		"too many requests, try again in a moment":                                  "too many requests, try again in a moment",
		"in /home/alice": "in ~",
	} {
		if got := forMachine(in, home, name); got != want {
			t.Errorf("forMachine(%q)\n got %q\nwant %q", in, got, want)
		}
	}
	// A short user name is left alone (it would hit words).
	if got := forMachine("me and you", "/home/me", "me"); got != "me and you" {
		t.Errorf("short name: %q", got)
	}
}

// An editor that does not start, and an error naming the home: the
// machine gets neither the path nor the user's name, the log has them.
func TestRunAnswersForMachine(t *testing.T) {
	exe, out := helper(t)
	home, err := os.UserHomeDir()
	if err != nil || home == "/" {
		t.Skip("no home")
	}
	u, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	missing := filepath.Join(home, ".local/bin/vmchamp-test-no-such-editor")
	for _, tc := range []struct {
		find func(string) (Editor, string, []string, error)
		want string // answer 7's error
	}{
		{zedAt(missing), "7 err cannot start zed on the host; vmchamp logs --bridge there says why"},
		{func(string) (Editor, string, []string, error) {
			return Editor{}, "", nil, errors.New("reading " + filepath.Join(home, "x") + " of " + u.Username + ": broken")
		}, "7 err reading " + HostPath + " of "},
	} {
		os.Remove(filepath.Join(out, "answers"))
		var log syncBuf
		if err := Run(context.Background(), Config{
			SSH: []string{exe, "answer"}, Alias: "m", Editor: tc.find,
			Running: func() (bool, error) { return false, nil }, Log: &log,
		}); err != nil {
			t.Fatal(err)
		}
		got := answersOf(t, out)
		if len(got) == 0 || !strings.HasPrefix(got[0], tc.want) {
			t.Errorf("answers %q, want %q…", got, tc.want)
		}
		for _, a := range got {
			if strings.Contains(a, home) || (len(u.Username) >= 3 && strings.Contains(strings.ReplaceAll(a, "vmchamp", ""), u.Username)) {
				t.Errorf("answer %q names the home or the user", a)
			}
		}
		if l := log.String(); !strings.Contains(l, home) {
			t.Errorf("the log lacks the full error:\n%s", l)
		}
	}
}
