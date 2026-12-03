//go:build !windows

package modeladapter

import (
	"os"
	"syscall"
)

// Opening a FIFO without O_NONBLOCK could wait forever before we can stat it.
func openReadFile(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
