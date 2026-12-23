//go:build !unix

package process

import "os"

func openPID(path string) (*os.File, bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0644)
	return f, false, err
}

func lockPID(*os.File, os.FileInfo) error { return nil }
func stalePID(int) bool                   { return false }
