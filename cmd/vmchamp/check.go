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

const machinesTimeout = 10 * time.Second

// sectionTimeout: a slower section becomes a warning.
const sectionTimeout = 15 * time.Second

// runSections runs all sections in parallel and returns them in order. A
// panic becomes a Fail and a timeout a Warn; neither stops the others.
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

// sectionName: "host" for check.Host.
func sectionName(fn func(*check.Env) check.Section) string {
	f := runtime.FuncForPC(reflect.ValueOf(fn).Pointer())
	if f == nil {
		return "check"
	}
	n := f.Name()
	n = n[strings.LastIndex(n, ".")+1:]
	return strings.ToLower(n)
}

// pending is a background value with a deadline (goAt).
type pending[T any] struct {
	ch       chan T
	deadline time.Time
}

// goAt's deadline counts from now, not from wait.
func goAt[T any](timeout time.Duration, f func() T) *pending[T] {
	r := &pending[T]{ch: make(chan T, 1), deadline: time.Now().Add(timeout)}
	go func() { r.ch <- f() }()
	return r
}

// wait returns ok false if f missed its deadline; f is abandoned.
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
