package plan

// A project's custom setup (package custom): run_layer into a layer of
// the project's own, on the features' layer (or the base), built as a
// feature layer is (a VM of its own or a build container, network
// internet, as root); run_user as the user in the machine at a start,
// once per version of it. The host's file goes into every machine at
// every start as CustomFile (Setup), for the user to read.

import (
	"encoding/base64"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// CustomFile is where a machine has the project's custom setup, as the
// host has it now (Setup writes it at every start): root's, for all to
// read.
const CustomFile = "/etc/vmchamp/custom.sh"

// CustomStateFile is what run_user's last run in the machine was: "HASH
// done" or "HASH failed" (CustomUserScript), HASH run_user's
// (custom.Hash).
const CustomStateFile = "/var/lib/vmchamp/custom-user.state"

// CustomLabel is a machine's label of the run_layer it was made with
// (custom.Hash; none: empty): another one is a new machine.
const CustomLabel = "vmchamp.custom-layer"

// CustomOwnerLabel is a container's custom layer image's label: the
// project key it is of (one project's only; a new one replaces it, rm
// removes it).
const CustomOwnerLabel = "vmchamp.layer-custom"

// CustomLayerRev is the revision of how a custom layer is built (with
// LayerRev): a new one builds new layers.
const CustomLayerRev = 1

// CustomLayerPrekey identifies a project's custom layer: on below (the
// features' layer key, or the base image's ID without features), of
// run_layer's hash, for the project key, its user and its sudo. A
// project's own: two projects never share one.
func CustomLayerPrekey(below, layerHash, projectKey, user string, noSudo bool) string {
	return Hash("custom layer rev " + strconv.Itoa(CustomLayerRev) + " " + strconv.Itoa(LayerRev) +
		"\nbelow " + below + "\nrun_layer " + layerHash + "\nproject " + projectKey +
		"\nuser " + user + "\nnosudo " + strconv.FormatBool(noSudo) + "\n")
}

// CustomHomeWrite is the start of CustomLayerScript's error when
// run_layer wrote under /home or /root.
const CustomHomeWrite = "vmchamp: run_layer wrote into /home or /root"

// HomeWriteError is the part of a layer build's output out from its
// error that it wrote under /home or /root (LayerHomeWrite,
// CustomHomeWrite) on: ok false if out has none.
func HomeWriteError(out string) (string, bool) {
	for _, m := range []string{LayerHomeWrite, CustomHomeWrite} {
		if i := strings.Index(out, m); i >= 0 {
			return strings.TrimSpace(out[i:]), true
		}
	}
	return "", false
}

// customRun is the script part that runs fn, the custom setup's
// function named name (its text as the file has it), from file
// (written first) with sh -e, in dir, in a clean environment: env
// (KEY=VALUE), ID and VERSION_ID of os-release, HOME home (shell
// words), PATH the system's. user: as $u, with USER, LOGNAME and
// XDG_RUNTIME_DIR ($x, if set); else as root. The run is the last line.
func customRun(name, fn, file, home, dir string, user bool, env []string) []string {
	run := "env -i PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin HOME=" + home
	if user {
		run = `runuser -u "$u" -- ` + run + ` USER="$u" LOGNAME="$u" SHELL=/bin/sh ${x:+XDG_RUNTIME_DIR="$x"}`
	}
	run += ` ID="$ID" VERSION_ID="$VERSION_ID" ` + quoteAll(env) + ` sh -c 'cd ` + dir + ` && exec sh -e "$0"' ` + file
	body := fn + name + "\n"
	return []string{
		`printf '%s' ` + shq.Quote(base64.StdEncoding.EncodeToString([]byte(body))) + ` | base64 -d > ` + file,
		`chmod 644 ` + file,
		`ID=$( (. /etc/os-release 2>/dev/null || . /usr/lib/os-release; printf '%s' "$ID") )`,
		`VERSION_ID=$( (. /etc/os-release 2>/dev/null || . /usr/lib/os-release; printf '%s' "${VERSION_ID-}") )`,
		run,
	}
}

// CustomLayerScript is what makes a custom layer, run as root (sh -c)
// on the layer below: run_layer (fn, its function as the file has it)
// with env (CustomEnv's for stage layer), HOME a dir of its own, in /;
// it fails if run_layer wrote under /home or /root, as LayerScript
// does, and last prints what the layer is (ParseLayerInfo; no
// features' sources).
func CustomLayerScript(fn string, env []string) string {
	const file = "/var/tmp/vmchamp-custom-layer.sh"
	lines := []string{
		"set -e",
		"umask 022",
		"m=$(mktemp /var/tmp/vmchamp-layer.XXXXXX)",
		"d=$(mktemp -d /var/tmp/vmchamp-custom-home.XXXXXX)",
		`trap 'rm -rf "$m" "$d" ` + file + `' EXIT`,
		// sync: the mark's change time is before anything run_layer does.
		"sleep 1",
	}
	lines = append(lines, customRun("run_layer", fn, file, `"$d"`, "/", false, env)...)
	lines = append(lines,
		`w=$(find /home /root -xdev -cnewer "$m" 2>/dev/null | head -n 20)`,
		`if [ -n "$w" ]; then echo "`+CustomHomeWrite+` (the home of a machine is the host's, mounted over it):" >&2; printf '  %s\n' $w >&2; exit 1; fi`,
		`echo "`+layerMark+`os-release $(base64 -w0 /etc/os-release 2>/dev/null || base64 -w0 /usr/lib/os-release)"`,
		// No features: an empty record of them.
		`echo "`+layerMark+`applied `+base64.StdEncoding.EncodeToString([]byte("{}"))+`"`,
	)
	return strings.Join(lines, "\n") + "\n"
}

// CustomUserMark starts CustomUserScript's line that says run_user ran
// already in this version (nothing done).
const CustomUserMark = "::vmchamp::custom "

// CustomUserScript is what start runs as root (sh -c) in a machine of
// user: run_user (fn, its function as the file has it) as user, in
// user's home, with env (CustomEnv's for stage user), unless its last
// run there was of hash and passed (CustomStateFile; then it only
// prints CustomUserMark+"done"). The run's end goes to
// CustomStateFile; its exit status is the script's.
func CustomUserScript(user, fn, hash string, env []string) string {
	const file = "/var/lib/vmchamp/custom-user.sh"
	lines := []string{
		"set -e",
		"umask 022",
		"u=" + shq.Quote(user),
		"want=" + shq.Quote(hash),
		`if [ "$(cat ` + CustomStateFile + ` 2>/dev/null)" = "$want done" ]; then echo "` + CustomUserMark + `done"; exit 0; fi`,
		"mkdir -p /var/lib/vmchamp",
		`h=$(getent passwd "$u" | cut -d: -f6)`,
		`x=/run/user/$(id -u "$u")`,
		`[ -d "$x" ] || x=`,
	}
	run := customRun("run_user", fn, file, `"$h"`, `"$HOME"`, true, env)
	lines = append(lines, run[:len(run)-1]...)
	lines = append(lines,
		"set +e",
		run[len(run)-1],
		"r=$?",
		"set -e",
		`if [ $r -eq 0 ]; then printf '%s done\n' "$want" > `+CustomStateFile+`; else printf '%s failed\n' "$want" > `+CustomStateFile+`; fi`,
		"exit $r",
	)
	return strings.Join(lines, "\n") + "\n"
}

// customSetup is Setup's part that puts the custom setup text into
// CustomFile ("": none, it goes).
func customSetup(text string) []string {
	if text == "" {
		return []string{"rm -f " + CustomFile}
	}
	return []string{
		"mkdir -p /etc/vmchamp",
		`printf '%s' ` + shq.Quote(base64.StdEncoding.EncodeToString([]byte(text))) + ` | base64 -d > ` + CustomFile + `.new`,
		"chmod 644 " + CustomFile + ".new",
		"mv -f " + CustomFile + ".new " + CustomFile,
	}
}
