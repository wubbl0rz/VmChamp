package plan

import (
	"encoding/base64"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// VMKernelPath is the script that keeps VMKernel and VMInitrd at the newest
// installed kernel: the base's build makes the first ones with it, RepairFile
// runs it after every package transaction, Setup at every start. The host
// takes the files from there for the next start (engine's vmkernel.go).
//
//	--id    prints what is there: 1 RELEASE MADE KERNELSIZE KERNELSUM INITRDSIZE INITRDSUM
//	--send  prints the two files, one after the other
const VMKernelPath = "/opt/vmchamp/vm-kernel"

// vmKernelTool is what differs between the kernel packages.
type vmKernelTool struct {
	// images are the shell patterns of installed kernels' images, version
	// the command setting $v to the version of the image $f.
	images, version string
	// ready are commands that exit 0 while $v ($src) is still being installed.
	ready []string
	// initrd are commands (set -e) that make the initramfs of $v at $out.
	initrd []string
	// keepModules: the package manager deletes the running kernel's modules
	// on an upgrade (pacman, whose lock file the script knows; apt and dnf keep the running kernel).
	keepModules bool
}

// moduleVersion is the version of /usr/lib/modules/VERSION/vmlinuz.
const moduleVersion = `v=${f%/vmlinuz}; v=${v##*/}`

// vmKernelScript is VMKernelPath with t. It never fails a transaction: only
// --build, --id and --send exit with something else than 0.
func vmKernelScript(t vmKernelTool) string {
	l := []string{
		"#!/bin/sh",
		"# vm-kernel (installed by vmchamp): the newest installed kernel and an",
		"# initramfs for it in /boot/vmchamp, where the host takes them from for the",
		"# next vmchamp start. Runs after every package transaction and at every",
		"# start. --again makes them anew, for a kernel vmchamp gave up.",
		"export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C",
		"umask 022",
		"d=/boot/vmchamp mods=/usr/lib/modules log=/var/log/vmchamp-kernel.log",
		`say() { echo "vmchamp: $*" >&2; }`,
		`mkdir -p "$d"`,
		`exec 9> /run/vmchamp-kernel.lock`,
		`case ${1-} in`,
		`--id) cat "$d/id" 2>/dev/null; exit 0 ;;`,
		`--send) flock -s -w 60 9 || exit 1; exec cat "$d/vmlinuz" "$d/initrd" ;;`,
		`esac`,
		`flock -w 600 9 || exit 0`,
		`r=$(uname -r)`,
	}
	if t.keepModules {
		l = append(l,
			"# The package manager deletes the modules of the kernel that runs. Hard",
			"# links of them, made before (--pre), take their place until a start runs",
			"# the new kernel. Such a dir has no vmlinuz: it is no installed kernel.",
			`k=$mods/.vmchamp-keep`,
			`if [ "${1-}" = --pre ]; then`,
			`	if [ -e "$mods/$r/vmlinuz" ]; then`,
			`		rm -rf "$k"`,
			`		{ mkdir "$k" && cp -al "$mods/$r" "$k/$r" && rm -f "$k/$r/vmlinuz" "$k/$r/pkgbase" && : > "$k/$r/.vmchamp-kept"; } || say "cannot keep the modules of the running kernel $r"`,
			`	fi`,
			`	exit 0`,
			`fi`,
			"# A start in the middle of a transaction, whose own hook comes later.",
			`if [ "${1-}" = --start ] && [ -e /var/lib/pacman/db.lck ]; then exit 0; fi`,
			`for f in "$k"/*/.vmchamp-kept; do`,
			`	[ -e "$f" ] || continue`,
			`	o=${f%/.vmchamp-kept}; o=${o##*/}`,
			`	[ ! -e "$mods/$o/vmlinuz" ] || continue`,
			`	rm -rf "${mods:?}/$o"; mv "$k/$o" "$mods/$o"`,
			`done`,
			`rm -rf "$k"`,
			`if [ "${1-}" = --start ] && [ -e "$mods/$r/vmlinuz" ]; then`,
			`	for f in "$mods"/*/.vmchamp-kept; do [ ! -e "$f" ] || rm -rf "${f%/.vmchamp-kept}"; done`,
			`fi`,
		)
	}
	l = append(l,
		`v=$(for f in `+t.images+`; do [ -s "$f" ] || continue; `+t.version+`; [ ! -d "$mods/$v" ] || echo "$v"; done | sort -V | tail -n 1)`,
		`[ -n "$v" ] || exit 0`,
		`for f in `+strings.ReplaceAll(t.images, "*", `"$v"`)+`; do src=$f; done`,
		`stamp="$v $(stat -Lc '%s %Y' "$src")"`,
		`if [ "${1-}" != --again ] && [ -s "$d/id" ] && [ "$(cat "$d/stamp" 2>/dev/null)" = "$stamp" ]; then exit 0; fi`,
	)
	l = append(l, t.ready...)
	l = append(l,
		`n=$d/.new out=$d/.new/initrd`,
		`rm -rf "$n"; mkdir "$n" || exit 0`,
		`make() (`,
		`	set -e`,
	)
	for _, c := range t.initrd {
		l = append(l, "\t"+c)
	}
	l = append(l,
		`	[ -s "$out" ]`,
		`	cp "$src" "$n/vmlinuz"`,
		`	chmod 644 "$out" "$n/vmlinuz"`,
		`	set -- $(sha256sum "$n/vmlinuz") $(sha256sum "$out")`,
		`	echo "1 $v $(date +%s) $(stat -c %s "$n/vmlinuz") $1 $(stat -c %s "$out") $3" > "$n/id"`,
		`	echo "$stamp" > "$n/stamp"`,
		`)`,
		// Not "if ! make": set -e does not work in a tested command.
		`if [ "${1-}" = --build ]; then make; else make > "$log" 2>&1; fi`,
		`if [ $? -ne 0 ]; then`,
		`	rm -rf "$n"`,
		`	say "no initramfs for the kernel $v ($log): the machine keeps the kernel it has"`,
		`	[ "${1-}" != --build ] || exit 1`,
		`	exit 0`,
		`fi`,
		"# id goes first and comes last: without it there is nothing to take.",
		`rm -f "$d/id"`,
		`for f in vmlinuz initrd stamp; do mv -f "$n/$f" "$d/$f"; done`,
		`sync`,
		`mv -f "$n/id" "$d/id"`,
		`rm -rf "$n"`,
		`if [ "${1-}" != --build ] && [ "$v" != "$r" ]; then say "kernel $v is ready: it runs after vmchamp stop and vmchamp start on the host"; fi`,
		`exit 0`,
	)
	return strings.Join(l, "\n") + "\n"
}

// vmKernelInstall writes VMKernelPath and runs it for the base's kernel.
func vmKernelInstall(t vmKernelTool) string {
	return `mkdir -p /opt/vmchamp; printf '%s' ` + shq.Quote(base64.StdEncoding.EncodeToString([]byte(vmKernelScript(t)))) +
		` | base64 -d > ` + VMKernelPath + `; chmod 755 ` + VMKernelPath + `; ` + VMKernelPath + ` --build`
}

// vmKernelSetup has VMKernelPath look for a kernel its hook missed (rpm -i, a
// machine that was killed), in the background: an initramfs takes a while.
const vmKernelSetup = `if [ -x ` + VMKernelPath + ` ]; then systemd-run --quiet --collect --unit=vmchamp-kernel ` + VMKernelPath + ` --start >/dev/null 2>&1 || true; fi`
