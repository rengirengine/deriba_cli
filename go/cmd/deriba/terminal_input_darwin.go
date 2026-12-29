package main

import "golang.org/x/sys/unix"

// The ioctl requests to read and change the settings of a terminal differ between macOS and Linux.
const (
	readTermios  = unix.TIOCGETA
	writeTermios = unix.TIOCSETA
)
