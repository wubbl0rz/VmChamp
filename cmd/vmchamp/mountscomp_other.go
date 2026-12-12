//go:build !linux

package main

import "context"

// machineSubdirs: mounts open works on Linux only, so its completion too.
var machineSubdirs = func(ctx context.Context, conf, alias, dir string) []string { return nil }
