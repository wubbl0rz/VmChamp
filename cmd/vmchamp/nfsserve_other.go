//go:build !darwin

package main

import (
	"context"
	"errors"
)

// runNFSServe: only a Mac mounts machine dirs with NFS.
func runNFSServe(context.Context, []string) error {
	return errors.New("vmchamp internal nfs-serve is for macOS")
}
