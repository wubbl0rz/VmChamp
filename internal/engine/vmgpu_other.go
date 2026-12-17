//go:build !linux

package engine

import (
	"context"
	"os"
)

// GPUAttach: no GPU machines here.
func GPUAttach(ctx context.Context, name string) (*os.File, error) { return nil, errGPULinux }
