//go:build !linux

package check

// mediaDirs are where removable drives are mounted (goneCheck.media).
// Without /proc/self/mountinfo nothing counts as mounted: a project
// below one of them is never gone for sure (rm asks).
var mediaDirs = []string{"/Volumes", "/media", "/mnt"}

// encrypted: no fscrypt here.
func encrypted(path string) bool { return false }
