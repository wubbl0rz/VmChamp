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

// vmMachineDir is the state dir of the vm machine name.
func vmMachineDir(name string) (string, error) {
	dir, err := engine.VMMachinesDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// vmConsoleLog is the serial console log of the vm machine name.
func vmConsoleLog(name string) (string, error) {
	dir, err := vmMachineDir(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "console.log"), nil
}

// vmDiskUse is what the root disk of the vm machine name takes of its
// size: its own overlay's blocks (what it wrote; the base and a
// features' layer below it are shared) of its virtual size, or an old
// raw disk's blocks (sparse) of its length; ok false without one.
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

// diskUse is the blocks of the file at path, in bytes, and its size.
func diskUse(path string) (used, size int64, ok bool) {
	var st unix.Stat_t
	if unix.Stat(path, &st) != nil {
		return 0, 0, false
	}
	return st.Blocks * 512, st.Size, true
}

// diskText is a disk's use as status and ls show it: "1.2 GiB of 20.0 GiB".
func diskText(used, size int64, sep string) string {
	return ui.Bytes(used) + sep + ui.Bytes(size)
}

// vmStatusLines is what status --verbose adds of the vm machine m: the
// end of the console of one that stopped without a power-off, as a
// section.
func vmStatusLines(w io.Writer, m *engine.Machine) {
	if tail := crashTail(m); tail != nil {
		ui.Section(w, "console")
		ui.KV(w, "end", "%s", ui.Dim("stopped without powering off · ")+ui.Cyan("vmchamp logs --console"))
		for _, l := range tail {
			fmt.Fprintln(w, "    "+ui.Plain(l))
		}
	}
}

// vmLsNote is what ls adds after the owner of the vm machine name: the
// backend and its disk use.
func vmLsNote(name string) string {
	n := " · vm"
	if used, size, ok := vmDiskUse(name); ok {
		n += " · disk " + diskText(used, size, " of ")
	}
	return n
}

// consoleTailLines is how much of a crashed machine's console status
// --verbose shows.
const consoleTailLines = 15

// crashTail is the end of the vm machine m's console when it stopped
// without powering off (a crash, a kill), nil if it did not or there is
// no console log.
func crashTail(m *engine.Machine) []string {
	if m.Backend != engine.BackendVM || m.Running() {
		return nil
	}
	path, err := vmConsoleLog(m.Name)
	if err != nil {
		return nil
	}
	// Its rotated part too, if the crash came just after a rotation.
	lines, _, err := tailParts(logParts(path, true), consoleTailLines)
	if err != nil || len(lines) == 0 || poweredOff(lines) {
		return nil
	}
	return lines
}

// poweredOff tells whether a console's last lines are of a clean end:
// the kernel's "reboot: Power down" (poweroff, vmchamp stop), shown even
// with quiet.
func poweredOff(lines []string) bool {
	for _, l := range lines[max(len(lines)-3, 0):] {
		if strings.Contains(l, "reboot: Power down") || strings.Contains(l, "reboot: System halted") {
			return true
		}
	}
	return false
}
