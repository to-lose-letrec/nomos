//go:build !unix

package main

import "io"

// terminalWidth reports 0 (unknown) on platforms without the unix terminal
// ioctl, which leaves long report lines to the terminal's own wrapping.
func terminalWidth(io.Writer) int { return 0 }
