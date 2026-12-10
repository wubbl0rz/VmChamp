//go:build !linux

package secret

import "context"

// The Secret Service is a Linux desktop's; a port names its own keyring
// (macOS: the login keychain) here.

func (r Rules) keyringCheck(map[string]string) error {
	return hostErr("the keyring (the Secret Service) is read on Linux only")
}

func (r Rules) keyringRead(context.Context, map[string]string) ([]byte, error) {
	return nil, hostErr("the keyring (the Secret Service) is read on Linux only")
}
