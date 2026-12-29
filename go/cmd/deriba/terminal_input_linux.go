package main

import "golang.org/x/sys/unix"

// readTermios and writeTermios are the ioctl requests that read and change the settings of a terminal.
const (
	readTermios  = unix.TCGETS
	writeTermios = unix.TCSETS
)
