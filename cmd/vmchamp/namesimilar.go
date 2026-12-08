package main

// Whether two directory names look like one renamed into the other
// (start's hint after a mv that renamed the directory too, takeover).

import (
	"strings"
	"unicode"
)

// similarNames says whether directory names a and b look like one
// renamed into the other: after normalising both (normName), one
// contains the other (app and app3, myshop and my-shop-old), or their
// Jaro-Winkler similarity is at least 0.85. An empty normalised name
// matches nothing.
func similarNames(a, b string) bool {
	a, b = normName(a), normName(b)
	if a == "" || b == "" {
		return false
	}
	return strings.Contains(a, b) || strings.Contains(b, a) || jaroWinkler(a, b) >= 0.85
}

// normName is name in lower case without '-', '_', '.' and trailing
// digits: My-Shop_2 is myshop.
func normName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '.' {
			return -1
		}
		return unicode.ToLower(r)
	}, name)
	return strings.TrimRightFunc(name, func(r rune) bool { return r >= '0' && r <= '9' })
}

// jaroWinkler is the Jaro-Winkler similarity of a and b (by runes):
// 1 for equal ones, 0 for ones with nothing in common; a common prefix
// (up to 4) counts more (scale 0.1).
func jaroWinkler(a, b string) float64 {
	s, t := []rune(a), []rune(b)
	if len(s) == 0 && len(t) == 0 {
		return 1
	}
	if len(s) == 0 || len(t) == 0 {
		return 0
	}
	// Equal runes match within this distance, each rune once.
	window := max(max(len(s), len(t))/2-1, 0)
	sm, tm := make([]bool, len(s)), make([]bool, len(t))
	matches := 0
	for i := range s {
		for j := max(0, i-window); j < min(len(t), i+window+1); j++ {
			if !tm[j] && s[i] == t[j] {
				sm[i], tm[j] = true, true
				matches++
				break
			}
		}
	}
	if matches == 0 {
		return 0
	}
	// Matched runes out of order, in pairs.
	half, j := 0, 0
	for i := range s {
		if !sm[i] {
			continue
		}
		for !tm[j] {
			j++
		}
		if s[i] != t[j] {
			half++
		}
		j++
	}
	m := float64(matches)
	jaro := (m/float64(len(s)) + m/float64(len(t)) + (m-float64(half/2))/m) / 3
	prefix := 0
	for prefix < min(4, len(s), len(t)) && s[prefix] == t[prefix] {
		prefix++
	}
	return jaro + float64(prefix)*0.1*(1-jaro)
}
