//go:build !darwin

package engine

// vmScreens: on Linux the desktop is Xvnc in the machine, behind ssh.
const vmScreens = false
