package main

import (
	"fmt"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// wouldAsk is the error when a command would ask q without a terminal:
// behaviour never depends on a terminal, so it names the flags that
// answer instead, on a line of their own.
func wouldAsk(q, flags string) error {
	parts := strings.Split(flags, " or ")
	for i, f := range parts {
		parts[i] = ui.Cyan(f)
	}
	return fmt.Errorf("no terminal to answer: %s\n  pass %s", q, strings.Join(parts, " or "))
}

// answer is how start or scratch answers its questions: ask in a terminal
// (else wouldAsk), or as --yes or --no say.
type answer int

const (
	answerAsk answer = iota // ask in a terminal
	answerYes               // start --yes: rebuild, replace
	answerNo                // start --no: keep the machine as it is, a hint
)
