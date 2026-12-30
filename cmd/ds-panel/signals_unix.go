//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

func notifyRestartSignal() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGUSR2)
	return ch, func() {
		signal.Stop(ch)
	}
}
