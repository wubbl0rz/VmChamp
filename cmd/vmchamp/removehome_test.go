package main

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
)

// removeHome asks the engine to empty a home only when the user may not
// remove what is in it, and removes the rest after; when the engine
// cannot either, the error says how to.
func TestRemoveHome(t *testing.T) {
	dir := t.TempDir()
	denied := &fs.PathError{Op: "unlinkat", Path: dir + "/x", Err: fs.ErrPermission}
	var calls []string
	var tries int
	var removeErrs []error
	var emptyErr error
	oldRemove, oldEmpty := removeTree, emptyDir
	t.Cleanup(func() { removeTree, emptyDir = oldRemove, oldEmpty })
	removeTree = func(d string) error {
		calls = append(calls, "remove "+d)
		err := removeErrs[tries]
		tries++
		return err
	}
	emptyDir = func(_ context.Context, d string) error {
		calls = append(calls, "empty "+d)
		return emptyErr
	}
	for _, c := range []struct {
		name    string
		removes []error
		empty   error
		want    []string
		err     string
	}{
		{"removed", []error{nil}, nil, []string{"remove"}, ""},
		{"other error", []error{errors.New("busy")}, nil, []string{"remove"}, "busy"},
		{"other users' files", []error{denied, nil}, nil, []string{"remove", "empty", "remove"}, ""},
		{"engine fails too", []error{denied}, errors.New("no engine"), []string{"remove", "empty"}, "no engine): sudo rm -rf"},
	} {
		calls, tries, removeErrs, emptyErr = nil, 0, c.removes, c.empty
		err := removeHome(context.Background(), dir)
		var got []string
		for _, call := range calls {
			op, d, _ := strings.Cut(call, " ")
			if d != dir {
				t.Errorf("%s: %s", c.name, call)
			}
			got = append(got, op)
		}
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
		if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%s: error %v, want %q", c.name, err, c.err)
		}
	}
}
