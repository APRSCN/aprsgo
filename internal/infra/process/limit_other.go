//go:build !unix

package process

import "errors"

// EnsureFileLimit raises the soft file descriptor limit if required
func EnsureFileLimit(minimum int) error { return CheckFileLimit(minimum) }

// CheckFileLimit verifies the requested limit without changing the process
func CheckFileLimit(minimum int) error {
	if minimum > 0 {
		return errors.New("FileLimit requires Unix")
	}
	return nil
}
