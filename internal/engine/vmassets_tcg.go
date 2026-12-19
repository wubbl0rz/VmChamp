//go:build arm64tcg && vmassets && amd64 && linux

package engine

import _ "embed"

// The emulator bundle (emulate.go), with the tag arm64tcg.
//
//go:embed vmassets/vmassets-tcg-arm64.tar.xz
var vmAssetsTCG []byte

func init() { tcgAssets = vmAssetsTCG }
