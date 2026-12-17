//go:build krun && darwin && arm64

package main

/*
#include <stdint.h>
*/
import "C"

// resizeDisplay: until libkrun can (libkrun-display-resize.patch), the
// guest keeps its mode.
func resizeDisplay(ctx C.uint32_t, w, h uint32) {}
