// vmchamp-popup shows a machine's question in a window of its own on the
// X display (DISPLAY; also one forwarded over ssh -X) and prints the
// answer.
//
// It reads one request as JSON on stdin and writes one result as JSON on
// stdout (see internal/popup): exit 0 with a result, also when the
// window was closed without an answer; exit 2 with the reason on stderr
// when there is none (a bad request, no display).
//
//	echo '{"machine":"myapp","text":"May I have gh-token?",
//	  "buttons":[{"id":"once","label":"Allow once"},{"id":"deny","label":"Deny"}],
//	  "focus":"deny"}' | vmchamp-popup
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/popup"
)

func main() {
	if len(os.Args) > 1 {
		fmt.Fprintln(os.Stderr, "usage: vmchamp-popup < request.json (no arguments)")
		os.Exit(2)
	}
	q, err := popup.ReadRequest(os.Stdin)
	if err != nil {
		fail(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	r, err := popup.Show(ctx, q, "")
	if err != nil {
		fail(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(r); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "vmchamp-popup:", err)
	os.Exit(2)
}
