//go:build !darwin

package main

import "errors"

// helperSource: the USB helper is a Mac's.
var helperSource = func() (string, error) { return "", errors.New("the USB helper is for a Mac") }
