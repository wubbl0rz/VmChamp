package plan

import "strconv"

// freeGIDStep makes the host gid free for the user's own group when the
// image has a system group there under another name (a Mac's staff 20 is
// Debian's dialout): that group moves to the highest free gid below 1000,
// its files with it, and the user step then makes a group named u with
// gid. A group named u or users (the shared group of openSUSE and others)
// is kept as the user's group. It ends in " && ", or is "" for a gid of
// 1000 or more and for 100 (users in every base): Linux users' user step,
// and so their base hashes, stay as they were (no MachineRev bump).
func freeGIDStep(gid int, u string) string {
	if gid >= 1000 || gid == 100 {
		return ""
	}
	g := strconv.Itoa(gid)
	return "{ g=$(getent group " + g + ") || g=; g=${g%%:*}; }" +
		" && if [ -n \"$g\" ] && [ \"$g\" != " + u + " ] && [ \"$g\" != users ]; then" +
		" n=999 && while getent group \"$n\" >/dev/null; do n=$((n-1)); done" +
		" && groupmod -g \"$n\" \"$g\"" +
		" && { ! command -v find >/dev/null || find / -xdev -gid " + g + " -exec chgrp -h \"$n\" {} +; }; fi && "
}
