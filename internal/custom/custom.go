// Package custom is a project's custom setup: a shell script of the
// user's on the host (project.CustomFile) with exactly two functions,
// run_layer and run_user. run_layer runs as root once into a layer of
// the project's own (cached, on the features' layer), run_user as the
// user in the machine at its first start and after it changed. Nothing
// else may stand outside them but comments and blank lines, so that
// each part is known on its own: a change of run_user alone builds
// nothing. This package reads and checks the file; it never runs it.
package custom

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// The two functions, by their names.
const (
	Layer = "run_layer"
	User  = "run_user"
)

// Template is a new custom setup: both functions, empty (":"), with what
// they get and examples commented out. A file that is not there is the
// same as this.
const Template = `#!/bin/sh
# Custom setup of this project's machines (vmchamp setup opens it).
# Only the two functions below; nothing outside them but comments.
# Each runs with sh -e. Both get: VMCHAMP_STAGE (layer or user), ID and
# VERSION_ID (os-release), VMCHAMP_FAMILY (debian ubuntu fedora rhel
# arch), VMCHAMP_PKG (apt dnf pacman), VMCHAMP_KIND (vm container),
# VMCHAMP_USER, VMCHAMP_SUDO (yes no), VMCHAMP_PROJECT.
# The whole file, run_layer too, is readable in the machine
# (/etc/vmchamp/custom.sh): put no secrets in it.

# As root, once, into a layer of this project's own (cached): packages,
# files in /etc, services. No /work and no home here (HOME is a temporary
# dir); it must not write to /home or /root. A change makes the next
# start build the layer and the machine anew.
# With sudo=no, vmchamp takes away sudo, the groups sudo, wheel, admin
# and docker, its sudoers and setuid bits at every start.
run_layer() {
	:
	# case $VMCHAMP_PKG in
	# apt) apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y tree ;;
	# dnf) dnf install -y tree ;;
	# pacman) pacman -Syu --noconfirm tree ;;
	# esac
}

# As the user, without sudo, in the home, in the project's network mode:
# at the first start of a new machine and after it changed. /work is
# there. It fails: a warning, and it runs again at the next start.
run_user() {
	:
	# cd /work && mise install
}
`

// Script is a custom setup as read: the body of each function (the
// lines between its head and its "}"), "" when there is no file.
type Script struct {
	LayerBody, UserBody string
}

// head is a function's first line: its name, "()", "{", alone.
var head = regexp.MustCompile(`^(run_layer|run_user)[ \t]*\(\)[ \t]*\{[ \t]*$`)

// Parse reads a custom setup: exactly run_layer and run_user, each once,
// each from a line "NAME() {" to a line "}" at its start; outside them
// only comments ("#") and blank lines. An empty text (blanks only) is an
// error too: Parse(Template) is how a missing file reads.
func Parse(text string) (Script, error) {
	if strings.TrimSpace(text) == "" {
		return Script{}, errors.New("the file is empty: it needs run_layer() and run_user()")
	}
	var sc Script
	seen := map[string]bool{}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		m := head.FindStringSubmatch(l)
		if m == nil {
			if strings.HasPrefix(t, Layer) || strings.HasPrefix(t, User) {
				return Script{}, fmt.Errorf("line %d: write the function's head alone on its line, as %s() {", i+1, strings.Fields(strings.NewReplacer("(", " ", "{", " ").Replace(t))[0])
			}
			return Script{}, fmt.Errorf("line %d: only comments may stand outside run_layer and run_user", i+1)
		}
		name := m[1]
		if seen[name] {
			return Script{}, fmt.Errorf("line %d: %s a second time", i+1, name)
		}
		seen[name] = true
		end := -1
		for j := i + 1; j < len(lines); j++ {
			if strings.TrimRight(lines[j], " \t") == "}" {
				end = j
				break
			}
		}
		if end < 0 {
			return Script{}, fmt.Errorf("line %d: %s has no end: a line with only } at its start", i+1, name)
		}
		body := strings.Join(lines[i+1:end], "\n")
		if name == Layer {
			sc.LayerBody = body
		} else {
			sc.UserBody = body
		}
		i = end
	}
	for _, n := range []string{Layer, User} {
		if !seen[n] {
			return Script{}, fmt.Errorf("there is no %s() {: both functions must be there (empty: a line with :)", n)
		}
	}
	return sc, nil
}

// Check is Parse, and each function checked by sh -n (it reads, it runs
// nothing). An error names the function and the line in the file.
func Check(text string) (Script, error) {
	sc, err := Parse(text)
	if err != nil {
		return sc, err
	}
	for _, f := range []struct{ name, body string }{{Layer, sc.LayerBody}, {User, sc.UserBody}} {
		if err := syntax(f.name, f.body); err != nil {
			return sc, fmt.Errorf("%s: %w", f.name, err)
		}
	}
	return sc, nil
}

// syntax checks the function name with body by sh -n.
func syntax(name, body string) error {
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(Function(name, body))
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return fmt.Errorf("cannot check it: %w", err)
		}
		return errors.New(strings.TrimSpace(strings.ReplaceAll(out.String(), "sh: ", "")))
	}
	return nil
}

// Function is the function name with body, as the file has it.
func Function(name, body string) string {
	return name + "() {\n" + body + "\n}\n"
}

// Empty tells whether body does nothing: only ":", comments and blank
// lines. An empty run_layer builds no layer, an empty run_user runs
// nothing.
func Empty(body string) bool {
	for l := range strings.SplitSeq(body, "\n") {
		t := strings.TrimSpace(l)
		if t != "" && t != ":" && !strings.HasPrefix(t, "#") {
			return false
		}
	}
	return true
}

// Hash identifies body as it runs: "" when it is Empty. Trailing blanks
// on lines and blank lines around it do not count.
func Hash(body string) string {
	if Empty(body) {
		return ""
	}
	ls := strings.Split(body, "\n")
	for i, l := range ls {
		ls[i] = strings.TrimRight(l, " \t")
	}
	h := sha256.Sum256([]byte(strings.Trim(strings.Join(ls, "\n"), "\n")))
	return hex.EncodeToString(h[:])[:16]
}

// Read reads the custom setup at path: the Template's when there is no
// file. A file that does not parse is an error naming it.
func Read(path string) (Script, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Parse(Template)
	}
	if err != nil {
		return Script{}, err
	}
	sc, err := Parse(string(b))
	if err != nil {
		return Script{}, fmt.Errorf("the custom setup %s: %w (vmchamp setup edits it)", path, err)
	}
	return sc, nil
}

// Edited tells whether the file at path is there and not the Template.
func Edited(path string) bool {
	b, err := os.ReadFile(path)
	return err == nil && string(b) != Template
}
