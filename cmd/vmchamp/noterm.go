package main

import "fmt"

// wouldAsk is the error of cmd where it would ask q and there is no
// terminal to ask in (canAsk): what a command does never depends on a
// terminal, so it does not pick an answer itself but names the flags
// that give one on the command line.
func wouldAsk(cmd, q, flags string) error {
	return fmt.Errorf("%s would ask: %s · no terminal to answer: pass %s", cmd, q, flags)
}

// answer is how start (or scratch) answers its questions: in a terminal
// (or an error naming the flags without one, wouldAsk), or as start --yes
// or --no say.
type answer int

const (
	answerAsk answer = iota // ask in a terminal
	answerYes               // start --yes: rebuild, replace
	answerNo                // start --no: keep the machine as it is, a hint
)
