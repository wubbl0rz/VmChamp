package main

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// What status, ls and logs show of a vm machine, from its files.

func vmMachineDir(name string) (string, error) {
	dir, err := engine.VMMachinesDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// vmDiskUse is the space the machine's own disk overlay uses (base and
// feature layers below it are shared) and its virtual size; for a raw
// disk its allocated blocks and length.
func vmDiskUse(name string) (used, size int64, ok bool) {
	dir, err := vmMachineDir(name)
	if err != nil {
		return 0, 0, false
	}
	if chain, err := engine.DiskChain(filepath.Join(dir, "root.qcow2")); len(chain) > 0 && err == nil {
		return chain[0].Allocated, chain[0].Size, true
	}
	return diskUse(filepath.Join(dir, "root.raw"))
}

// diskUse is the allocated bytes of the file at path and its size.
func diskUse(path string) (used, size int64, ok bool) {
	var st unix.Stat_t
	if unix.Stat(path, &st) != nil {
		return 0, 0, false
	}
	return st.Blocks * 512, st.Size, true
}

// diskText formats disk use, e.g. "1.2 GiB of 20.0 GiB".
func diskText(used, size int64, sep string) string {
	return ui.Bytes(used) + sep + ui.Bytes(size)
}

// vmStatusLines adds to status --verbose the console tail of a vm machine
// that stopped without powering off.
func vmStatusLines(w io.Writer, m *engine.Machine) {
	if tail := crashTail(m); tail != nil {
		ui.Section(w, "console")
		ui.KV(w, "end", "%s", ui.Dim("stopped without powering off · ")+ui.Cyan("vmchamp logs --console"))
		for _, l := range tail {
			fmt.Fprintln(w, "    "+ui.Plain(l))
		}
	}
}

// vmDiskNote is ls's disk use note, "" without a disk.
func vmDiskNote(name string) string {
	if used, size, ok := vmDiskUse(name); ok {
		return " · disk " + diskText(used, size, " of ")
	}
	return ""
}

const consoleTailLines = 15

// crashTail is the end of m's console if it stopped without powering off
// (crash, kill); nil otherwise.
func crashTail(m *engine.Machine) []string {
	if !m.Caps().Console || m.Running() {
		return nil
	}
	path := engine.PathsOf(m, "").Console
	if path == "" {
		return nil
	}
	// Include the rotated part in case the crash came right after rotation.
	lines, _, err := tailParts(logParts(path, true), consoleTailLines)
	if err != nil || len(lines) == 0 || poweredOff(lines) {
		return nil
	}
	return lines
}

// poweredOff tells whether the console ends cleanly; the kernel prints
// "reboot: Power down" even with quiet.
func poweredOff(lines []string) bool {
	for _, l := range lines[max(len(lines)-3, 0):] {
		if strings.Contains(l, "reboot: Power down") || strings.Contains(l, "reboot: System halted") {
			return true
		}
	}
	return false
}
