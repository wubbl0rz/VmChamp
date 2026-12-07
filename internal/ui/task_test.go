package ui

import (
	"bytes"
	"io"
	"os"
	"testing"
	"time"
)

// Without a terminal (as in go test) a Task is a line per phase, and
// warnings go straight to stdout.
func TestTaskNotLive(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	task := NewTask("app", time.Now())
	if task.Spinner() != nil {
		t.Error("a spinner without a terminal")
	}
	task.Phase("building %s", "the image")
	task.Detail("not shown")
	task.Warn("look")
	task.Pause()()
	task.Stop()
	os.Stdout = stdout
	w.Close()
	var out bytes.Buffer
	io.Copy(&out, r)
	if want := "app: building the image\nwarning: look\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

// The time a question waits (Ask) is not part of Elapsed.
func TestTaskAskHoldsClock(t *testing.T) {
	start := time.Now()
	task := NewTask("app", start)
	defer task.Stop()
	resume := task.Ask()
	const asked = 50 * time.Millisecond
	time.Sleep(asked)
	resume()
	if e, all := task.Elapsed(), time.Since(start); e > all-asked {
		t.Errorf("elapsed %v of %v counts the question", e, all)
	}
}
