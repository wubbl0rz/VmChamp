// Package fork copies a project to another host (vmchamp fork): its
// settings, network rules, the global groups and own features they
// use, its home kept on the host and, unless the target has it already,
// the project directory. Not the machine: the target's vmchamp start
// builds it anew. The source stays as it is: a fork, never a move nor a
// sync back.
//
// Both ends are vmchamp, as git's over ssh: the source runs
// `vmchamp internal fork-receive` on the target and talks to it over
// that one connection, stdin one way, stdout the other:
//
//	source → target  "vmchamp-fork <Proto>\n", then the Manifest (one JSON line)
//	target → source  a Reply (one JSON line): ok with its notes, or why not (nothing changed)
//	source → target  each of Manifest.Parts in order: a tar stream, then its Trailer (one JSON line)
//	target → source  a Reply: done, or why not (nothing changed)
//
// The target checks everything it can before a part goes (Check). It
// unpacks each part into a temp dir beside where it goes and moves them
// into place only once all came, settings last. A receiver killed on the
// way leaves temp dirs listed in a journal (stale.go); the next receive
// cleans them up.
//
// The same stream kept in a file is vmchamp export's (file.go).
//
// The project's re-keying on this host (vmchamp move, move
// --relink) is in rekey.go: what is named by the project's directory.
package fork

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Magic starts the stream, followed by a space, Proto and a newline.
const Magic = "vmchamp-fork"

// Proto is the version of the stream. A target that reads another one
// refuses, naming both versions.
const Proto = 1

// The parts a Manifest may send, in this order.
const (
	PartHome = "home" // the home kept on the host
	PartDir  = "dir"  // the project directory
)

// Part is a tree the source sends after the target's ok: what Measure
// found in it.
type Part struct {
	Name  string `json:"name"` // PartHome, PartDir
	Bytes int64  `json:"bytes"`
	Files int    `json:"files"`
}

// Manifest is everything but the trees, sent first.
type Manifest struct {
	Proto   int    `json:"proto"`
	Version string `json:"version"` // the source's vmchamp (version.String)
	From    string `json:"from"`    // the source's host name, for the notes
	// Made is when an export file was made (RFC 3339), "" over ssh.
	Made string `json:"made,omitempty"`

	Name    string `json:"name"`    // the machine's name
	Scratch bool   `json:"scratch"` // a scratch machine: no directory
	// Dir is the project directory on the target as the user wrote it
	// (after host:): absolute, ~/…, or relative to the target user's
	// home, as scp takes it. The target resolves it (ResolveDir).
	Dir string `json:"dir"`
	// NoDir: the directory is on the target already (a git clone);
	// it must be there. Else it must not be, and PartDir brings it.
	NoDir bool   `json:"no_dir"`
	User  string `json:"user"` // the machine user's name on the source

	Settings string  `json:"settings"`        // the settings file
	Rules    *string `json:"rules,omitempty"` // the rules file, nil: none
	// RulesErrors is how many lines of Rules the source's vmchamp does
	// not read itself: the target refuses only lines it reads worse.
	RulesErrors int               `json:"rules_errors,omitempty"`
	Custom      *string           `json:"custom,omitempty"`   // the custom setup, nil: none
	Groups      string            `json:"groups,omitempty"`   // the global groups the rules use, as blocks
	Features    map[string]string `json:"features,omitempty"` // the user's own features the settings use: name → file

	Parts []Part `json:"parts,omitempty"` // in the order they follow
}

// Part is the part name of m, nil if it sends none.
func (m *Manifest) Part(name string) *Part {
	for i := range m.Parts {
		if m.Parts[i].Name == name {
			return &m.Parts[i]
		}
	}
	return nil
}

// Reply is the target's answer: OK, or Error (and the command that fixes
// it, Fix: to run on the target, or "" none). Notes say what it did or
// will do.
type Reply struct {
	OK      bool     `json:"ok"`
	Proto   int      `json:"proto"`
	Version string   `json:"version"`
	Error   string   `json:"error,omitempty"`
	Fix     string   `json:"fix,omitempty"`
	Notes   []string `json:"notes,omitempty"`
	Dir     string   `json:"dir,omitempty"`  // the project directory there, resolved
	Home    string   `json:"home,omitempty"` // where the home is (done)
}

// Trailer follows each part's tar stream: what the source sent, which
// the target checks against what it got.
type Trailer struct {
	Files  int    `json:"files"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"` // of the tar stream
}

// TargetMark names the target in the receiver's messages (Place.Host):
// Send puts in the name the user gave it on the source (me@desktop),
// as the target's own host name may be another one.
const TargetMark = "{target}"

// named is r with TargetMark in its messages as target.
func (r Reply) named(target string) Reply {
	rp := strings.NewReplacer(TargetMark, target)
	r.Error, r.Fix = rp.Replace(r.Error), rp.Replace(r.Fix)
	if r.Notes != nil {
		notes := make([]string, len(r.Notes))
		for i, n := range r.Notes {
			notes[i] = rp.Replace(n)
		}
		r.Notes = notes
	}
	return r
}

// RemoteError is a Reply's error, for the source to print; Fix is a
// command to run on the target, or "".
type RemoteError struct{ Msg, Fix string }

func (e *RemoteError) Error() string {
	if e.Fix != "" {
		return e.Msg + ": " + e.Fix
	}
	return e.Msg
}

// writeLine writes v as one JSON line.
func writeLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// maxLine bounds a JSON line (the manifest holds files, not the trees).
const maxLine = 16 << 20

// readLine reads one JSON line into v.
func readLine(r *bufio.Reader, v any) error {
	var line []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return err
		}
		line = append(line, chunk...)
		if len(line) > maxLine {
			return errors.New("line too long")
		}
		if !isPrefix {
			break
		}
	}
	return json.Unmarshal(line, v)
}

// writeHello starts the stream.
func writeHello(w io.Writer) error {
	_, err := fmt.Fprintf(w, "%s %d\n", Magic, Proto)
	return err
}

// maxHello bounds the hello line ("vmchamp-fork N"): a peer that sends
// no newline is not read on and on.
const maxHello = 256

// readHello reads the stream's start: the peer's Proto.
func readHello(r *bufio.Reader) (int, error) {
	var line []byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		if b == '\n' {
			break
		}
		if len(line) >= maxHello {
			return 0, errors.New("not a vmchamp fork stream (its first line is too long)")
		}
		line = append(line, b)
	}
	rest, ok := strings.CutPrefix(string(line), Magic+" ")
	if !ok {
		return 0, errors.New("not a vmchamp fork stream")
	}
	n, err := strconv.Atoi(rest)
	if err != nil {
		return 0, errors.New("not a vmchamp fork stream")
	}
	return n, nil
}
