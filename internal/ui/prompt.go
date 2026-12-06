package ui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// Interactive reports whether stdin is a terminal, so that vmchamp can ask.
// Not only a character device: /dev/null is one too.
func Interactive() bool {
	_, err := unix.IoctlGetTermios(int(os.Stdin.Fd()), getTermios)
	return err == nil
}

// Ask asks q on w and reads the answer from r: "q [def] ". An empty
// answer, or the end of r, is def. Ctrl+C (ctx done) ends it with ctx's
// error; r is then still being read, so the caller must not ask again.
func Ask(ctx context.Context, r *bufio.Reader, w io.Writer, q, def string) (string, error) {
	return ask(ctx, r, w, fmt.Sprintf("%s %s ", q, paint(dim, "["+def+"]")), def)
}

// Field asks for one setting as a KV line: "    name      myproj › ". An
// empty answer is def; "?" shows help and asks again. Ctrl+C as in Ask.
func Field(ctx context.Context, r *bufio.Reader, w io.Writer, label, def, help string) (string, error) {
	for {
		a, err := ask(ctx, r, w, fmt.Sprintf("    %s %s %s ", paint(dim, fmt.Sprintf("%-10s", label)), def, paint(bold+cyan, "›")), def)
		if err != nil || a != "?" {
			return a, err
		}
		Help(w, help)
	}
}

// FieldYes is a yes/no Field, asked until it gets one.
func FieldYes(ctx context.Context, r *bufio.Reader, w io.Writer, label string, def bool, help string) (bool, error) {
	d := "no"
	if def {
		d = "yes"
	}
	for {
		a, err := Field(ctx, r, w, label, d, help)
		if err != nil {
			return false, err
		}
		if ok, valid := yesNo(a); valid {
			return ok, nil
		}
		Invalid(w, fmt.Sprintf("%q is not yes or no", a), help)
	}
}

// Invalid reports an answer that does not do, the way check reports an
// error: "error: msg", then the help indented below.
func Invalid(w io.Writer, msg, help string) {
	fmt.Fprintln(w, Tag(KindError), msg)
	Help(w, help)
}

func ask(ctx context.Context, r *bufio.Reader, w io.Writer, prompt, def string) (string, error) {
	fmt.Fprint(w, prompt)
	line, err := readLine(ctx, r)
	if ctx.Err() != nil {
		fmt.Fprintln(w)
		return "", ctx.Err()
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if errors.Is(err, io.EOF) && line == "" {
		fmt.Fprintln(w)
	}
	if line = strings.TrimSpace(line); line == "" {
		return def, nil
	}
	return line, nil
}

// readLine reads a line of r, or gives up when ctx is done: main catches
// Ctrl+C (signal.NotifyContext), so a read that waits on would swallow it.
func readLine(ctx context.Context, r *bufio.Reader) (string, error) {
	type result struct {
		line string
		err  error
	}
	c := make(chan result, 1)
	go func() {
		line, err := r.ReadString('\n')
		c <- result{line, err}
	}()
	select {
	case res := <-c:
		return res.line, res.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Confirm asks a yes/no question, def being the answer to an empty line,
// until it gets one.
func Confirm(ctx context.Context, r *bufio.Reader, w io.Writer, q string, def bool) (bool, error) {
	hint := "y/N"
	if def {
		hint = "Y/n"
	}
	for {
		a, err := Ask(ctx, r, w, q, hint)
		if err != nil {
			return false, err
		}
		if a == hint {
			return def, nil
		}
		if ok, valid := yesNo(a); valid {
			return ok, nil
		}
		fmt.Fprintln(w, "    "+paint(dim, "y or n"))
	}
}

// yesNo reads a yes or a no; valid is false for anything else.
func yesNo(a string) (ok, valid bool) {
	switch strings.ToLower(a) {
	case "y", "yes", "j", "ja":
		return true, true
	case "n", "no", "nein":
		return false, true
	}
	return false, false
}
