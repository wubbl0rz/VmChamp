// Package shq quotes words for a POSIX shell (sh, bash, zsh). Stdlib only.
package shq

import "strings"

// Quote is s as one shell word, always in single quotes.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Word is s as one shell word: as it is where it holds only characters no
// shell treats specially (for a command shown to the user, say), else
// Quote(s).
func Word(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+=:@,%") == "" {
		return s
	}
	return Quote(s)
}
