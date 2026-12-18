package engine

import (
	"os"
	"strconv"
)

// sunPathMax is sockaddr_un's sun_path size, the NUL included.
const sunPathMax = 108

// osUserRunDir is logind's runtime dir of the user.
func osUserRunDir() string { return "/run/user/" + strconv.Itoa(os.Getuid()) }
