package main

import (
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// machinesTimeout bounds asking the backends for the machines.
const machinesTimeout = 10 * time.Second

// sectionTimeout bounds one section of self status: it is left out of
// the report, as a warning, if it takes longer.
const sectionTimeout = 15 * time.Second

// runSections runs every section at once, each at most timeout, and
// returns them in the order of fns. A section that panics comes back as
// a Fail of it, one that takes longer than timeout as a Warn; neither
// stops the others.
func runSections(e *check.Env, fns []func(*check.Env) check.Section, timeout time.Duration) []check.Section {
	out := make([]check.Section, len(fns))
	var wg sync.WaitGroup
	for i, fn := range fns {
		wg.Go(func() { out[i] = runSection(e, fn, sectionName(fn), timeout) })
	}
	wg.Wait()
	return out
}

func runSection(e *check.Env, fn func(*check.Env) check.Section, name string, timeout time.Duration) check.Section {
	done := make(chan check.Section, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- check.Section{Title: name, Items: []check.Item{{
					Status: check.Fail, Label: name, Detail: fmt.Sprintf("crashed: %v", r),
					Hint: "a bug in vmchamp: please report it",
				}}}
			}
		}()
		done <- fn(e)
	}()
	select {
	case s := <-done:
		if s.Title == "" {
			s.Title = name
		}
		return s
	case <-time.After(timeout):
		return check.Section{Title: name, Items: []check.Item{{
			Status: check.Warn, Label: name, Detail: fmt.Sprintf("no result within %s, skipped", ui.Dur(timeout)),
		}}}
	}
}

// sectionName is the name of a section's function, lower case: "host" for
// check.Host.
func sectionName(fn func(*check.Env) check.Section) string {
	f := runtime.FuncForPC(reflect.ValueOf(fn).Pointer())
	if f == nil {
		return "check"
	}
	n := f.Name()
	n = n[strings.LastIndex(n, ".")+1:]
	return strings.ToLower(n)
}

// pending is a value one of status's parts computes in the background
// (goAt): at most its timeout is waited for.
type pending[T any] struct {
	ch       chan T
	deadline time.Time
}

// goAt runs f at once and returns its result to wait for, at most
// timeout from now.
func goAt[T any](timeout time.Duration, f func() T) *pending[T] {
	r := &pending[T]{ch: make(chan T, 1), deadline: time.Now().Add(timeout)}
	go func() { r.ch <- f() }()
	return r
}

// wait is r's value, ok false (the zero value) if f did not end by its
// deadline: it is left behind.
func (r *pending[T]) wait() (v T, ok bool) {
	t := time.NewTimer(time.Until(r.deadline))
	defer t.Stop()
	select {
	case v = <-r.ch:
		return v, true
	case <-t.C:
		return v, false
	}
}
