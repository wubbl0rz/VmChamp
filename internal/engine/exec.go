package engine

import (
	"fmt"
	"io"
	"strings"
)

// ExecOptions is a command run in a running machine (Backend.Exec).
type ExecOptions struct {
	User    string   // "" is root (the image's USER)
	WorkDir string   // "" is the backend's default
	Command []string // the command and its arguments
	// Stdout and Stderr get the command's output as it comes (--stream).
	// Both nil: it is collected, and a failure carries it.
	Stdout, Stderr io.Writer
	// Stdin is the command's input (nil: empty). It keeps a secret out of
	// the command line, which every process in the machine can read.
	Stdin io.Reader
}

// ExecError is a command run with Backend.Exec that exited with Code
// (not 0).
type ExecError struct {
	Command []string
	Code    int
	Output  string // what it printed on stderr, unless it was streamed
}

func (e *ExecError) Error() string {
	msg := fmt.Sprintf("%s exited with %d", strings.Join(e.Command, " "), e.Code)
	if e.Output != "" {
		msg += ": " + e.Output
	}
	return msg
}
