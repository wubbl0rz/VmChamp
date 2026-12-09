package main

import "fmt"

// wouldAsk is the error when cmd would ask q without a terminal: behaviour
// never depends on a terminal, so it names the flags that answer instead.
func wouldAsk(cmd, q, flags string) error {
	return fmt.Errorf("%s would ask: %s · no terminal to answer: pass %s", cmd, q, flags)
}

// answer is how start or scratch answers its questions: ask in a terminal
// (else wouldAsk), or as --yes or --no say.
type answer int

const (
	answerAsk answer = iota // ask in a terminal
	answerYes               // start --yes: rebuild, replace
	answerNo                // start --no: keep the machine as it is, a hint
)
