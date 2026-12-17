//go:build !darwin

package check

// helperNow: the USB helper is a Mac's.
func helperNow() helperFacts { return helperFacts{} }
