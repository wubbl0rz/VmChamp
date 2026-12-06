package ui

import (
	"strings"
	"unicode"
)

// Scores of Fuzzy: each character matched, a match at the start of a
// word (after a space, dot, dash, slash, colon, underscore, star or at
// the start), one right after the previous match, the first match at
// the very start; a gap between matches costs per character skipped (up
// to fuzzyGapMax), and so do the characters before the first match.
const (
	fuzzyChar        = 16
	fuzzyWordStart   = 8
	fuzzyConsecutive = 10
	fuzzyFirst       = 4
	fuzzyGap         = 1
	fuzzyGapMax      = 12
)

// wordStart tells whether t[i] starts a word.
func wordStart(t []rune, i int) bool {
	if i == 0 {
		return true
	}
	switch t[i-1] {
	case ' ', '.', '-', '/', ':', '_', '*', '@':
		return true
	}
	return false
}

// Fuzzy tells whether the characters of pattern are in s in order (case
// does not count, spaces in pattern are left out) and how well: the
// higher the score, the better. Of all the ways they are in s the best
// counts: a row per character of pattern keeps the best score for it at
// each place in s (O(len(pattern)·len(s))).
func Fuzzy(pattern, s string) (int, bool) {
	var p []rune
	for _, r := range strings.ToLower(pattern) {
		if !unicode.IsSpace(r) {
			p = append(p, r)
		}
	}
	if len(p) == 0 {
		return 0, true
	}
	t := []rune(strings.ToLower(s))
	if len(p) > len(t) {
		return 0, false
	}
	const none = -1 << 30
	bonus := func(j int) int {
		if wordStart(t, j) {
			return fuzzyChar + fuzzyWordStart
		}
		return fuzzyChar
	}
	// prev[j]: the best score of p[:i] with its last character at t[j].
	prev, cur := make([]int, len(t)), make([]int, len(t))
	for j := range t {
		prev[j] = none
		if t[j] == p[0] {
			prev[j] = bonus(j) - min(j, fuzzyGapMax)*fuzzyGap
			if j == 0 {
				prev[j] += fuzzyFirst
			}
		}
	}
	for i := 1; i < len(p); i++ {
		// Over k < j-1: the best prev[k] less its gap j-1-k, and the
		// best prev[k] (whose gap is at the cap).
		run, top := none, none
		for j := range t {
			if j >= 2 {
				run = max(run, prev[j-2]) - fuzzyGap
				top = max(top, prev[j-2])
			}
			cur[j] = none
			if t[j] != p[i] {
				continue
			}
			best := max(run, top-fuzzyGapMax*fuzzyGap)
			if j >= 1 && prev[j-1] > none {
				best = max(best, prev[j-1]+fuzzyConsecutive)
			}
			if best > none/2 {
				cur[j] = best + bonus(j)
			}
		}
		prev, cur = cur, prev
	}
	best := none
	for _, v := range prev {
		best = max(best, v)
	}
	return best, best > none/2
}
