package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func call(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return code, out.String() + errOut.String()
}

// generate, sign and verify; each way a signature can be wrong is
// refused: the file, the comment, another key, the release key (the
// default, which is not this test key), a missing signature.
func TestVerify(t *testing.T) {
	d := t.TempDir()
	pub, key := filepath.Join(d, "k.pub"), filepath.Join(d, "k.key")
	if c, out := call(t, "generate", "-p", pub, "-s", key); c != 0 {
		t.Fatalf("generate: %d %s", c, out)
	}
	if c, _ := call(t, "generate", "-p", pub, "-s", key); c != 1 {
		t.Error("generate overwrote a key")
	}
	pf, _ := os.ReadFile(pub)
	line := publicLine(string(pf))
	sums := filepath.Join(d, "SHA256SUMS")
	if err := os.WriteFile(sums, []byte("x  vmchamp-linux-amd64\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, out := call(t, "sign", "-s", key, "-m", sums, "-t", "vmchamp 1.2.3"); c != 0 {
		t.Fatalf("sign: %d %s", c, out)
	}
	if c, out := call(t, "verify", "-P", line, "-m", sums, "-t", "vmchamp 1.2.3"); c != 0 || !strings.Contains(out, `trusted comment "vmchamp 1.2.3"`) {
		t.Fatalf("verify: %d %s", c, out)
	}
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"comment":     {[]string{"-P", line, "-m", sums, "-t", "vmchamp 1.2.4"}, `signed for "vmchamp 1.2.3", not "vmchamp 1.2.4"`},
		"release key": {[]string{"-m", sums, "-t", "vmchamp 1.2.3"}, "signed with another key"},
		"no sig":      {[]string{"-P", line, "-m", sums, "-x", sums + ".none", "-t", "vmchamp 1.2.3"}, "no such file"},
	} {
		if code, out := call(t, append([]string{"verify"}, c.args...)...); code != 1 || !strings.Contains(out, c.want) {
			t.Errorf("%s: %d %s, want %q", name, code, out, c.want)
		}
	}
	other := filepath.Join(d, "o")
	call(t, "generate", "-p", other+".pub", "-s", other+".key")
	of, _ := os.ReadFile(other + ".pub")
	if code, out := call(t, "verify", "-P", publicLine(string(of)), "-m", sums, "-t", "vmchamp 1.2.3"); code != 1 || !strings.Contains(out, "signed with another key") {
		t.Errorf("other key: %d %s", code, out)
	}
	if err := os.WriteFile(sums, []byte("y  vmchamp-linux-amd64\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := call(t, "verify", "-P", line, "-m", sums, "-t", "vmchamp 1.2.3"); code != 1 || !strings.Contains(out, "bad signature") {
		t.Errorf("changed file: %d %s", code, out)
	}
	if code, _ := call(t, "verify", "-m", sums); code != 2 {
		t.Errorf("no -t: %d, want 2", code)
	}
}
