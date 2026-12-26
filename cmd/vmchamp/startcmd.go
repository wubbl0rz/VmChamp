package main

// start -- COMMAND (scratch too): run a command in the machine instead of
// the interactive shell, with its stdin, stdout and stderr, and exit with
// its code.

import (
	"os"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// runArgv is the command after the -- of start (scratch); nil: the shell.
var runArgv []string

// runTTY (--tty, -t): the command gets a terminal (ssh -tt), whether or
// not there is one here.
var runTTY bool

// runMode: the command line runs a command (start -- COMMAND). vmchamp's
// own failures then exit with ownExit, apart from the command's codes.
var runMode bool

// ownExit is the exit code of a failure of vmchamp (or ssh) while it runs
// a command: ssh's own.
const ownExit = 255

// failCode is code, or ownExit when vmchamp runs a command.
func failCode(code int) int {
	if runMode {
		return ownExit
	}
	return code
}

// runsCommand reports whether args after the command cmd give a command to
// run (start -- COMMAND).
func runsCommand(cmd string, args []string) bool {
	return (cmd == "start" || cmd == "scratch") && slices.Contains(args, "--")
}

// beforeDash is args up to the first --: what vmchamp reads, the rest is
// a command's (help there is the command's --help).
func beforeDash(args []string) []string {
	if i := slices.Index(args, "--"); i >= 0 {
		return args[:i]
	}
	return args
}

// splitRun takes the command after the first -- off args: runArgv (non-nil
// when -- is there) and runMode.
func splitRun(args []string) []string {
	i := slices.Index(args, "--")
	runArgv, runMode = nil, i >= 0
	if i < 0 {
		return args
	}
	runArgv = append([]string{}, args[i+1:]...)
	return args[:i]
}

// checkRun refuses what does not go with -- COMMAND (cmd: start, scratch).
func checkRun(cmd string) {
	switch {
	case runArgv == nil && runTTY:
		commandError(cmd, "--tty goes with -- COMMAND")
	case runArgv == nil:
	case len(runArgv) == 0:
		commandError(cmd, "no command after --")
	case detach:
		commandError(cmd, "--detach and -- COMMAND: give one of them")
	case startNoViewer: // it holds the forward until Ctrl+C: no session
		commandError(cmd, "--no-viewer and -- COMMAND: give one of them")
	}
}

// runOutput sends what vmchamp itself prints while it starts the machine
// (progress, questions, the ready line, a build) to stderr, so stdout is
// only the output of the command. The command, exec'd, gets the real
// stdout. restore undoes it (tests, and an error before the exec).
func runOutput() (restore func()) {
	if runArgv == nil {
		return func() {}
	}
	out := os.Stdout
	os.Stdout = os.Stderr
	live := ui.Redetect()
	return func() { os.Stdout = out; live() }
}

// sessionCommand is what ssh runs in the machine: a login shell, in /work
// (a scratch machine: in the home); with run, run through that shell
// (bash -lc: the PATH and environment of a session, no greeting), each
// word quoted for it.
func sessionCommand(scratch bool, run []string) string {
	cd := "cd " + plan.WorkDir + " 2>/dev/null; "
	if scratch {
		cd = ""
	}
	if run == nil {
		return cd + `exec "$SHELL" -l`
	}
	return cd + `exec "$SHELL" -lc ` + shq.Quote(shellLine(run))
}

// shellLine is argv as one line for a POSIX shell, each word quoted.
func shellLine(argv []string) string {
	words := make([]string, len(argv))
	for i, a := range argv {
		words[i] = shq.Quote(a)
	}
	return strings.Join(words, " ")
}

// shownCommand is argv as the user would type it, for a hint.
func shownCommand(argv []string) string {
	words := make([]string, len(argv))
	for i, a := range argv {
		words[i] = shellWord(a)
	}
	return strings.Join(words, " ")
}

// sshTTY is ssh's terminal option: -t for the shell, -T for a command
// (its output stays bytes, no CR), -tt for one with --tty.
func sshTTY(run []string, tty bool) string {
	switch {
	case run == nil:
		return "-t"
	case tty:
		return "-tt"
	}
	return "-T"
}
