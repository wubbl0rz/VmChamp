package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/popup"
)

// runPopup is `vmchamp internal popup`: the bridge's question window on
// the X display (DISPLAY, XAUTHORITY). It reads a popup.Request as JSON
// on stdin and writes the line "shown" once the window is drawn, then
// the popup.Result as JSON: exit 0 with a result (also one closed
// without an answer), else the error.
//
//	vmchamp internal popup < request.json
func runPopup(ctx context.Context, args []string) error {
	fl := newFlags("internal popup")
	parseFlags(fl, args)
	if fl.NArg() != 0 {
		commandError(fl.Name(), "want no arguments: the request comes on stdin")
	}
	q, err := popup.ReadRequest(os.Stdin)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	var mu sync.Mutex
	r, err := popup.Show(ctx, q, "", func() {
		mu.Lock()
		defer mu.Unlock()
		fmt.Println(popupShown)
	})
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	return json.NewEncoder(os.Stdout).Encode(r)
}

// popupShown is the line runPopup writes once the window is drawn.
const popupShown = "shown"
