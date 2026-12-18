//go:build krun && darwin && arm64

package main

/*
#include <stdint.h>
#include <libkrun.h>
*/
import "C"

import (
	"fmt"
	"os"
	"syscall"
)

// resizeDisplay asks the guest for a w x h display 0: libkrun
// (libkrun-display-resize.patch) changes its modes and tells the guest,
// whose desktop then takes the new preferred one.
func resizeDisplay(ctx C.uint32_t, w, h uint32) {
	if r := C.krun_display_resize(ctx, 0, C.uint32_t(w), C.uint32_t(h)); r < 0 {
		fmt.Fprintf(os.Stderr, "vmchamp-krun: display: resize to %dx%d: %v\n", w, h, syscall.Errno(-r))
	}
}
