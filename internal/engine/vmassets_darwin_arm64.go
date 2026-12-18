//go:build vmassets

package engine

import _ "embed"

//go:embed vmassets/vmassets-darwin-arm64.tar.xz
var vmAssetsDarwinARM64 []byte

func init() { vmAssets = vmAssetsDarwinARM64 }
