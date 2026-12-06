//go:build !linux

package guest

// askBridge: the bridge serves Linux machines only.
func askBridge(what, proto, target string) (string, error) { return "", ErrNoBridge }
