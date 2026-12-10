package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The run part, run for real (as root's, without runuser): the function
// runs with sh -e in dir, with env, ID and VERSION_ID, HOME, nothing of
// the caller's environment.
func TestCustomRunEnv(t *testing.T) {
	if _, err := os.Stat("/etc/os-release"); err != nil {
		t.Skip("no /etc/os-release")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "f.sh")
	fn := "run_layer() {\n\tprintf '%s|%s|%s|%s|%s|%s|%s\\n' \"$VMCHAMP_STAGE\" \"$VMCHAMP_PKG\" \"$HOME\" \"$(pwd)\" \"$ID\" \"${SECRET-unset}\" \"$1\"\n\tfalse\n\techo not reached\n}\n"
	lines := append([]string{"d=" + dir}, customRun("run_layer", fn, file, `"$d"`, "/", false, []string{"VMCHAMP_STAGE=layer", "VMCHAMP_PKG=apt"})...)
	cmd := exec.Command("sh", "-c", strings.Join(lines, "\n"))
	cmd.Env = append(os.Environ(), "SECRET=x")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("sh -e: false did not end it: %s", out)
	}
	got := strings.TrimSpace(string(out))
	if !strings.HasPrefix(got, "layer|apt|"+dir+"|/|") || !strings.Contains(got, "|unset|") || strings.Contains(got, "not reached") {
		t.Fatalf("%q", got)
	}
	if strings.HasSuffix(strings.Split(got, "|")[4], "|") || strings.Split(got, "|")[4] == "" {
		t.Fatalf("no ID: %q", got)
	}
}

func TestCustomLayerScript(t *testing.T) {
	s := CustomLayerScript("run_layer() {\n\tapt-get install -y tree\n}\n", []string{"VMCHAMP_STAGE=layer", "VMCHAMP_USER=max"})
	for _, want := range []string{"set -e", `HOME="$d"`, "'VMCHAMP_STAGE=layer'", "cd / && exec sh -e", CustomHomeWrite, layerMark + "os-release", layerMark + "applied e30="} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in\n%s", want, s)
		}
	}
	if strings.Contains(s, "runuser") {
		t.Error("run_layer runs as root")
	}
	li, err := ParseLayerInfo(layerMark + "os-release SUQ9ZGViaWFuCg==\n" + layerMark + "applied e30=\n")
	if err != nil || len(li.Sources) != 0 || li.OSRelease != "ID=debian\n" {
		t.Fatalf("%+v %v", li, err)
	}
}

func TestCustomUserScript(t *testing.T) {
	s := CustomUserScript("max", "run_user() {\n\tmise install\n}\n", "abc", []string{"VMCHAMP_STAGE=user"})
	for _, want := range []string{"u='max'", "want='abc'", `= "$want done" ]`, CustomUserMark + "done", `runuser -u "$u" -- env -i`, `HOME="$h"`, `cd "$HOME" && exec sh -e`, CustomStateFile, "failed"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in\n%s", want, s)
		}
	}
}

func TestCustomLayerPrekey(t *testing.T) {
	a := CustomLayerPrekey("below", "h", "proj-1", "max", false)
	for _, b := range []string{
		CustomLayerPrekey("below2", "h", "proj-1", "max", false),
		CustomLayerPrekey("below", "h2", "proj-1", "max", false),
		CustomLayerPrekey("below", "h", "proj-2", "max", false),
		CustomLayerPrekey("below", "h", "proj-1", "moritz", false),
		CustomLayerPrekey("below", "h", "proj-1", "max", true),
	} {
		if a == b {
			t.Fatal("prekey ignores a part")
		}
	}
}

func TestSetupCustom(t *testing.T) {
	if s := Setup(Machine{User: "u", Custom: "run_layer() {\n:\n}\n"}); !strings.Contains(s, "base64 -d > "+CustomFile+".new") {
		t.Fatal("no custom file")
	}
	if s := Setup(Machine{User: "u"}); !strings.Contains(s, "rm -f "+CustomFile) {
		t.Fatal("custom file not removed")
	}
	if msg, ok := HomeWriteError("x\n" + CustomHomeWrite + " (...):\n  /root/x\n"); !ok || !strings.HasPrefix(msg, CustomHomeWrite) {
		t.Fatal(msg)
	}
}
