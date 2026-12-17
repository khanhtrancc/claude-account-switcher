//go:build !windows && !darwin && !linux

package main

import "errors"

func showNotification(app, title, body string) error {
	return errors.New("notifications are not supported here")
}
