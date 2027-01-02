//go:build !unix

package video

import "os"

func identity(_ os.FileInfo, path string) string { return path }
