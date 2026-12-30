//go:build windows

package main

import "os"

func notifyRestartSignal() (<-chan os.Signal, func()) {
	return nil, func() {}
}
