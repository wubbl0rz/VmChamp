package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// The builder vm runs the RUN steps of an emulated arch's base (emulate.go)
// through qemu-user: the emulator bundle's static qemu-aarch64, registered
// in the builder's own binfmt_misc (never the host's). Flags: F opens the
// interpreter at registration, so it works in every container; O and C
// give setuid programs their credentials, as a native run would; P keeps
// argv[0].

// binfmtName is the handler's name in the builder's binfmt_misc.
const binfmtName = "vmchamp-aarch64"

// binfmtInterp is where the builder keeps qemu-aarch64.
const binfmtInterp = "/usr/local/lib/vmchamp/qemu-aarch64"

// aarch64Magic and aarch64Mask match an aarch64 ELF executable's header,
// as QEMU's scripts/qemu-binfmt-conf.sh has them.
const (
	aarch64Magic = `\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\xb7\x00`
	aarch64Mask  = `\xff\xff\xff\xff\xff\xff\xff\x00\xff\xff\xff\xff\xff\xff\xff\xff\xfe\xff\xff\xff`
)

// binfmtScript installs qemu-aarch64 from stdin and registers it, unless
// the same binary (by sha256, the argument) is registered already; under
// a lock, as runs share the builder.
func binfmtScript(sum string) string {
	reg := ":" + binfmtName + ":M::" + aarch64Magic + ":" + aarch64Mask + ":" + binfmtInterp + ":POCF"
	return strings.Join([]string{
		"set -e",
		"exec 9>/run/vmchamp-binfmt.lock",
		"flock 9",
		"h=/proc/sys/fs/binfmt_misc",
		"[ -e $h/register ] || modprobe binfmt_misc 2>/dev/null || true",
		"[ -e $h/register ] || mount -t binfmt_misc binfmt_misc $h",
		"want=" + shq.Quote(sum),
		"if [ -e $h/" + binfmtName + " ] && [ \"$(cat " + binfmtInterp + ".sha256 2>/dev/null)\" = \"$want\" ]; then cat >/dev/null; exit 0; fi",
		"[ ! -e $h/" + binfmtName + " ] || echo -1 > $h/" + binfmtName,
		"mkdir -p " + "/usr/local/lib/vmchamp",
		"cat > " + binfmtInterp + ".new",
		"[ \"$(sha256sum < " + binfmtInterp + ".new | cut -d' ' -f1)\" = \"$want\" ] || { echo 'qemu-aarch64: cut short on the way' >&2; exit 1; }",
		"chmod 0755 " + binfmtInterp + ".new",
		"mv " + binfmtInterp + ".new " + binfmtInterp,
		"printf '%s\\n' \"$want\" > " + binfmtInterp + ".sha256",
		"printf '%s' " + shq.Quote(reg) + " > $h/register",
	}, "\n")
}

// Emulate lets the builder run programs of the GOARCH arch (arm64 only):
// RUN steps of an emulated base's build. A no-op for the host's arch.
func (b *QBuilder) Emulate(ctx context.Context, arch string) error {
	if !Emulated(arch) {
		return nil
	}
	if arch != "arm64" {
		return fmt.Errorf("the builder emulates arm64 only, not %s", arch)
	}
	t := emulatorToolsFor(os.Getenv, false)
	if t.err != nil {
		return t.err
	}
	sum, err := fileSHA256(t.user)
	if err != nil {
		return fmt.Errorf("qemu-aarch64: %w", err)
	}
	f, err := os.Open(t.user)
	if err != nil {
		return err
	}
	defer f.Close()
	var stderr HeadBuffer
	err = SSHRun(ctx, b.ssh, SSHRunOptions{ExecOptions: ExecOptions{
		Command: []string{"sh", "-c", binfmtScript(sum)}, Stdin: f, Stdout: io.Discard, Stderr: &stderr,
	}})
	if err != nil {
		return fmt.Errorf("the builder's emulation of %s: %w%s", arch, err, indentTail(stderr.String()))
	}
	return nil
}

// indentTail is s, if any, on lines of its own after ": ".
func indentTail(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return ": " + s
}
