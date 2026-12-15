package sshagent

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Asker asks the user a Question out of band: a notice (a notification,
// else OSC 777 on the user's terminal) with two code words that
// vmchamp-confirm in the machine answers (Codes). Never a terminal
// prompt: the machine writes to it too.
type Asker struct {
	// Notice shows the question; end, if not nil, takes it away once
	// the question is over. Not ok if it reached nobody: the question
	// is denied at once, its words could never be read.
	Notice func(title, body string) (end func(), ok bool)
	Codes  *Codes
	// NewCode is a question's code (nil: NewCode).
	NewCode func() string
	// Late, if set, gets the answer to a question whose asker left
	// (ctx ended with ErrAskerGone): the question then stays open for
	// the rest of its time (Proxy.Late). Without it such a question ends.
	Late func(q Question, ans Answer)
	// Log, if set, says how the question went.
	Log func(format string, a ...any)
}

// ConfirmCommand is the command in the machine that answers with a code.
const ConfirmCommand = "vmchamp-confirm"

// ForWindow is the word before the code that allows for AllowWindow.
const ForWindow = "10m"

// QuestionText is q's notice: its title and body, code included. Short:
// a notification shows little, and the words must be in it. The command
// has a line of its own: a desktop that wraps the body (KDE) would break
// it in the middle; a terminal notice (OSC 777) gets a space instead.
func QuestionText(q Question, code string) (title, body string) {
	return fmt.Sprintf("%s · %s", q.Machine, q.Use.With(q.Key)),
		fmt.Sprintf("allow with:\n%s %s", ConfirmCommand, code)
}

// Confirm asks q until ctx ends (then Deny). Proxy.Confirm.
func (a *Asker) Confirm(ctx context.Context, q Question) Answer {
	newCode := a.NewCode
	if newCode == nil {
		newCode = NewCode
	}
	code := newCode()
	byCode, end := a.Codes.Open(code)
	until, timed := ctx.Deadline()
	endNotice, ok := a.Notice(QuestionText(q, code))
	if endNotice == nil {
		endNotice = func() {}
	}
	if !ok {
		end()
		a.logf("ssh agent: %s wanting to %s with %s · denied: the question reached nobody", q.Machine, q.Use, q.Key)
		return Deny
	}
	a.logf("ssh agent: asked whether %s may %s with %s", q.Machine, q.Use, q.Key)
	select {
	case ans := <-byCode:
		end()
		endNotice()
		if ans == replaced {
			return Deny
		}
		return ans
	case <-ctx.Done():
	}
	if a.Late == nil || !timed || !errors.Is(context.Cause(ctx), ErrAskerGone) {
		end()
		endNotice()
		a.logf("ssh agent: no answer to %s wanting to %s with %s · denied", q.Machine, q.Use, q.Key)
		return Deny
	}
	// ^C in the machine's only shell, to type the words there: the
	// answer counts for the next try.
	a.Codes.Left(code)
	a.logf("ssh agent: the program of %s that wanted to %s with %s left · its question stays open until %s", q.Machine, q.Use, q.Key, until.Format("15:04:05"))
	go func() {
		defer endNotice()
		defer end()
		t := time.NewTimer(time.Until(until))
		defer t.Stop()
		select {
		case ans := <-byCode:
			if ans == replaced {
				a.logf("ssh agent: the open question about %s ended: a new one took its place", q.Key)
				return
			}
			a.Late(q, ans)
		case <-t.C:
			a.logf("ssh agent: no answer to %s wanting to %s with %s", q.Machine, q.Use, q.Key)
		}
	}()
	return Deny
}

func (a *Asker) logf(f string, args ...any) {
	if a.Log != nil {
		a.Log(f, args...)
	}
}
