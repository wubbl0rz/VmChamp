//go:build arm64tcg && amd64 && linux

package engine

import _ "embed"

// The linux/arm64 vmchamp an emulated arm64 vm runs (emulate.go), with the
// tag arm64tcg (build.sh with VMCHAMP_ARM64=1).
//
//go:embed guestbin/vmchamp-linux-arm64.xz
var guestBinTCG []byte

func init() { guestBinaries["arm64"] = guestBinTCG }
