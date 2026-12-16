//go:build vmassets && amd64 && linux

package engine

import _ "embed"

//go:embed vmassets/vmassets-amd64.tar.xz
var vmAssetsAMD64 []byte

func init() { vmAssets = vmAssetsAMD64 }
