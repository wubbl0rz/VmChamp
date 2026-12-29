//go:build !linux

package engine

import (
	"context"
	"errors"
)

// usernsRestricted: AppArmor's restriction is Linux's.
func usernsRestricted() bool { return false }

// appArmorProfileLoaded: no AppArmor here.
func appArmorProfileLoaded() (loaded, ok bool) { return false, false }

// probeVirtiofsd: no vm backend here.
func probeVirtiofsd(ctx context.Context, bin string) error {
	return errors.New("not supported on this OS")
}

// shareFiles: no virtiofsd here, and libkrun's virtiofs keeps no file open
// per inode of the guest.
func shareFiles() uint64 { return 0 }

// HasLandlock: Landlock is Linux's.
func HasLandlock() bool { return false }

// LandlockABI: Landlock is Linux's.
func LandlockABI() int { return 0 }
