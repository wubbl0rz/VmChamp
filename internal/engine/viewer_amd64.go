//go:build viewer && amd64 && linux

package engine

import _ "embed"

//go:embed viewer/viewer-amd64.tar.xz
var viewerAMD64 []byte

func init() { viewerBundle = viewerAMD64 }
