//go:build windows

package workspace

import "os"

func openUploadFile(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
