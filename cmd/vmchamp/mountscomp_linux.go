package main

import (
	"context"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// machineSubdirsTimeout bounds machineSubdirs: a shell waits for completion.
const machineSubdirsTimeout = 2 * time.Second

// machineSubdirs lists the dirs in dir (absolute, ending in /) in the
// running machine over its ssh entry (conf, alias): their names, hidden
// ones too. Nothing when ssh fails or takes longer than
// machineSubdirsTimeout. The listing runs in sh, whatever the user's shell.
var machineSubdirs = func(ctx context.Context, conf, alias, dir string) []string {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, machineSubdirsTimeout)
	defer cancel()
	script := "cd -- " + shq.Quote(dir) + ` 2>/dev/null || exit 0
for f in * .*; do
	[ "$f" = . ] || [ "$f" = .. ] || { [ -d "$f" ] && printf '%s\n' "$f"; }
done
exit 0`
	c := exec.CommandContext(ctx, ssh, "-F", conf, "-o", "BatchMode=yes", "-o", "ConnectTimeout=2", alias, "sh -c "+shq.Quote(script))
	c.Stdin, c.Stderr = nil, io.Discard
	c.WaitDelay = 200 * time.Millisecond
	out, err := c.Output()
	if err != nil || len(out) == 0 {
		return nil
	}
	names := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(names) > 2000 {
		names = names[:2000]
	}
	return names
}
