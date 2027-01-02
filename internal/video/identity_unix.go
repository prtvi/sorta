//go:build unix

package video

import (
	"fmt"
	"os"
	"syscall"
)

func identity(fi os.FileInfo, path string) string {
	if stat, ok := fi.Sys().(*syscall.Stat_t); ok && stat.Ino != 0 {
		return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
	}
	return path
}
