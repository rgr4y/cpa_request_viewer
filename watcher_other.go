//go:build !linux

package main

import "time"

func watchLogsDirectory(_ string, stopCh <-chan struct{}, pokeCh <-chan struct{}, onChange func(dir string)) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-pokeCh:
			onChange(getLogsDir())
		case <-ticker.C:
			onChange(getLogsDir())
		}
	}
}
