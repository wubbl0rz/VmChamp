package settings

import "testing"

// Rekeyed names the new dir in the first line, keeps everything else as
// it was (also what this vmchamp would drop), and pins the name when
// the file had none (the new dir's name would else rename the machine).
func TestRekeyed(t *testing.T) {
	for _, tc := range []struct{ in, name, want string }{
		{"# vmchamp setup for /a/app; change it with: vmchamp setup\nname = \"app\"\nbackend = \"vm\"\nengine = \"x\"\n", "other",
			"# vmchamp setup for /b/new; change it with: vmchamp setup\nname = \"app\"\nbackend = \"vm\"\nengine = \"x\"\n"},
		{"# vmchamp setup for /a/app; change it with: vmchamp setup\nbackend = \"vm\"\n", "app",
			"# vmchamp setup for /b/new; change it with: vmchamp setup\nname = \"app\"\nbackend = \"vm\"\n"},
		{"backend = \"vm\"\n", "app", "# vmchamp setup for /b/new; change it with: vmchamp setup\nname = \"app\"\nbackend = \"vm\"\n"},
	} {
		if got := string(Rekeyed([]byte(tc.in), "/b/new", tc.name)); got != tc.want {
			t.Errorf("Rekeyed(%q) =\n%s\nwant\n%s", tc.in, got, tc.want)
		}
	}
	if got := Header("/x\ny"); got != "# vmchamp setup for /x?y; change it with: vmchamp setup\n" {
		t.Errorf("Header with a newline: %q", got)
	}
}
