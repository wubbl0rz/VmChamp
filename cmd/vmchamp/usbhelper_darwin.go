package main

import (
	"path/filepath"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// helperSource is this vmchamp's helper, the file the install copies: the
// bundle's vmchamp-usbd, beside vmchamp-krun.
func helperSource() (string, error) {
	k, err := engine.KrunTool()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(k), "vmchamp-usbd"), nil
}
