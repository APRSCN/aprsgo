//go:build !unix

package app

import "errors"

func detach(options) error { return errors.New("background mode requires Unix") }

func enterServiceAccount(o *options) error {
	if o.root != "" || o.user != "" {
		return errors.New("service account and root directory options require Unix")
	}
	return nil
}
