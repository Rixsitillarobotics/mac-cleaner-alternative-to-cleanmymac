//go:build !darwin

package main

import "errors"

func openWindow(string) error { return errors.New("no native window on this system") }
