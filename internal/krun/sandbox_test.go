package krun

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The profile opens the files of the Spec and no others, each for what it is
// used for, and no path can be read as a rule.
func TestSandbox(t *testing.T) {
	const odd = `/w/a")(allow default)("`
	s := Spec{
		Kernel: "/b/vmlinuz", Initrd: "/b/initrd", Net: "/r/net.sock",
		PidFile: "/r/krun.pid", Control: "/r/krun.sock", ConsoleSocket: "/r/consoled.sock",
		Disks:   []Disk{{Path: "/m/root.qcow2", Qcow2: true, Backing: []string{"/b/root.raw"}}, {Path: "/m/seed", ReadOnly: true}},
		Shares:  []Share{{Tag: "vol0", Dir: odd}, {Tag: "vmchamp", Dir: "/g", ReadOnly: true}},
		Vsock:   []VsockPort{{Port: 22, Socket: "/r/vsock-22.sock"}},
		Display: &Display{Socket: "/r/display.sock", Width: 1280, Height: 800},
	}
	profile, params := s.Sandbox()
	if !strings.HasPrefix(profile, "(version 1)\n(deny default)\n") || strings.Contains(profile, "/") {
		t.Errorf("profile:\n%s", profile)
	}
	if len(params)%2 != 0 {
		t.Fatalf("params %q", params)
	}
	value := map[string]string{}
	for p := range slices.Chunk(params, 2) {
		value[p[0]] = p[1]
	}
	var got []string
	for _, m := range regexp.MustCompile(`(?m)^\(allow (.*) \((literal|subpath|ipc-posix-name-prefix) \(param "(P\d+)"\)\)\)$`).FindAllStringSubmatch(profile, -1) {
		got = append(got, m[2]+" "+value[m[3]]+": "+m[1])
	}
	const write = "file-read* file-write*"
	want := []string{
		"literal /b/vmlinuz: file-read*",
		"literal /b/initrd: file-read*",
		"literal /m/root.qcow2: " + write,
		"literal /b/root.raw: file-read*",
		"literal /m/seed: file-read*",
		"subpath " + odd + ": " + write + " file-link file-clone",
		"subpath /g: file-read*",
		"literal /r/net.sock: network-outbound",
		"literal /r/krun.sock: " + write + " network-bind network-inbound",
		"literal /r/vsock-22.sock: " + write + " network-bind network-inbound",
		"literal /r/display.sock: " + write + " network-bind network-inbound",
		"ipc-posix-name-prefix vmchamp-krun." + strconv.Itoa(os.Getpid()) + ".: ipc-posix-shm-read* ipc-posix-shm-write-create ipc-posix-shm-write-data ipc-posix-shm-write-unlink",
		"literal /r/krun.pid: " + write,
	}
	if !slices.Equal(got, want) {
		t.Errorf("rules:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if n := strings.Count(profile, "(allow "); n != len(want)+2 {
		t.Errorf("%d rules:\n%s", n, profile)
	}

	// Nothing for what a vm does not have.
	profile, _ = Spec{Kernel: "/k", Initrd: "/i", PidFile: "/p", Control: "/c"}.Sandbox()
	if strings.Contains(profile, "outbound") || strings.Contains(profile, "subpath") || strings.Contains(profile, "shm") {
		t.Errorf("bare:\n%s", profile)
	}
}
