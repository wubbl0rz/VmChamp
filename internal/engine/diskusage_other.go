//go:build !linux

package engine

import (
	"context"
	"errors"
)

// TreeSize is Linux-only for now: elsewhere there is no size.
func TreeSize(ctx context.Context, dir string) (int64, error) {
	return 0, errors.ErrUnsupported
}
