package sshagent

import (
	"context"
	"errors"
	"fmt"
)

// ErrNoButtons is Asker.Buttons' error where the desktop's notifications
// have no buttons (no "actions"), or there is no notification server.
var ErrNoButtons = errors.New("the notifications here have no buttons")

// Button keys of a question's notification.
const (
	BtnAllow    = "allow"
	BtnAllowFor = "allow10"
	BtnDeny     = "deny"
	// Dismissed is Buttons' answer when the user closed the notification.
	Dismissed = "dismissed"
)

// Buttons are a question's buttons: key and label.
var Buttons = [][2]string{{BtnAllow, "Allow"}, {BtnAllowFor, "Allow 10 min"}, {BtnDeny, "Deny"}}

// Asker asks the user a Question out of band: a notification with
// Buttons where the desktop has them, and always code words (Codes)
// that vmchamp-confirm in the machine answers. Never through a terminal
// alone: the machine writes to it too.
type Asker struct {
	// Buttons shows a notification with Buttons and is the key of the
	// one pressed, Dismissed when the user closed it, "" when it expired
	// or closed otherwise; ErrNoButtons where none can be shown. It ends
	// (and closes it) when ctx ends.
	Buttons func(ctx context.Context, title, body string, buttons [][2]string) (string, error)
	// Notice shows a notice without buttons (a notification, else OSC
	// 777 on the user's terminal); false if it reached nobody: the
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

// QuestionText is q's notification: its title and body, code included.
func QuestionText(q Question, code string) (title, body string) {
	title = fmt.Sprintf("%s · ssh key %s", q.Machine, q.Key)
	body = fmt.Sprintf("%s wants to %s with %s.\nTo allow, in %s: %s %s", q.Machine, q.Use, q.Key, q.Machine, ConfirmCommand, code)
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
	title, body := QuestionText(q, code)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // closes the notification
	byButton := make(chan Answer, 1)
	go func() {
		key, err := a.Buttons(ctx, title, body, Buttons)
		if err != nil {
			if !errors.Is(err, ErrNoButtons) {
				a.logf("ssh agent: the question's notification: %v", err)
			}
			if !a.Notice(title, body) {
				a.logf("ssh agent: %s wanting to %s with %s · denied: the question reached nobody", q.Machine, q.Use, q.Key)
				byButton <- Deny
			}
			return // the code alone answers
		}
		switch key {
		case BtnAllow:
			byButton <- Allow
		case BtnAllowFor:
			byButton <- AllowFor
		case BtnDeny, Dismissed:
			byButton <- Deny
		}
		// "": the notification expired or went otherwise: the code
		// still answers until ctx ends.
	}()
	select {
	case ans := <-byButton:
		return ans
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
