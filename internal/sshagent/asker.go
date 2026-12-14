package sshagent

import (
	"context"
	"fmt"
)

// Asker asks the user a Question out of band: a notice (a notification,
// else OSC 777 on the user's terminal) with two code words that
// vmchamp-confirm in the machine answers (Codes). Never a terminal
// prompt: the machine writes to it too.
type Asker struct {
	// Notice shows the question; false if it reached nobody: the
	// question is denied at once, its words could never be read.
	Notice func(title, body string) bool
	Codes  *Codes
	// NewCode is a question's code (nil: NewCode).
	NewCode func() string
	// Log, if set, says how the question went.
	Log func(format string, a ...any)
}

// ConfirmCommand is the command in the machine that answers with a code.
const ConfirmCommand = "vmchamp-confirm"

// ForWindow is the word before the code that allows for AllowWindow.
const ForWindow = "10m"

// QuestionText is q's notice: its title and body, code included.
func QuestionText(q Question, code string) (title, body string) {
	title = fmt.Sprintf("%s · ssh key %s", q.Machine, q.Key)
	body = fmt.Sprintf("%s wants to %s with %s.\nIn %s, to allow: %s %s · for 10 min: %s %s %s",
		q.Machine, q.Use, q.Key, q.Machine, ConfirmCommand, code, ConfirmCommand, ForWindow, code)
	return title, body
}

// Confirm asks q until ctx ends (then Deny). Proxy.Confirm.
func (a *Asker) Confirm(ctx context.Context, q Question) Answer {
	newCode := a.NewCode
	if newCode == nil {
		newCode = NewCode
	}
	code := newCode()
	byCode, end := a.Codes.Open(code)
	defer end()
	if !a.Notice(QuestionText(q, code)) {
		a.logf("ssh agent: %s wanting to %s with %s · denied: the question reached nobody", q.Machine, q.Use, q.Key)
		return Deny
	}
	select {
	case ans := <-byCode:
		return ans
	case <-ctx.Done():
		a.logf("ssh agent: no answer to %s wanting to %s with %s · denied", q.Machine, q.Use, q.Key)
		return Deny
	}
}

func (a *Asker) logf(f string, args ...any) {
	if a.Log != nil {
		a.Log(f, args...)
	}
}
