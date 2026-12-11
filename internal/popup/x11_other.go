//go:build !linux

package popup

import (
	"context"
	"errors"
)

// Show is only on Linux for now.
func Show(ctx context.Context, q Request, display string, shown func()) (Result, error) {
	return Result{}, errors.ErrUnsupported
}
