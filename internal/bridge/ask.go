package bridge

import "errors"

// ErrNoButtons is Desktop.Ask's error where no notification with buttons
// can be shown: no notification server, or one without "actions".
var ErrNoButtons = errors.New("the notifications here have no buttons")

// Dismissed is Desktop.Ask's answer when the user closed the notification
// without a button.
const Dismissed = "dismissed"
