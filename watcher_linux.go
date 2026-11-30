//go:build linux

package main

import (
	"syscall"
	"time"
)

func watchLogsDirectory(initialDir string, stopCh <-chan struct{}, pokeCh <-chan struct{}, onChange func(dir string)) {
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC)
	if err != nil {
		watchLogsFallback(stopCh, pokeCh, onChange)
		return
	}

	watchedDir := initialDir
	wd, _ := syscall.InotifyAddWatch(fd, watchedDir, syscall.IN_CLOSE_WRITE|syscall.IN_MOVED_TO)

	fsEvents := make(chan struct{}, 8)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, errR := syscall.Read(fd, buf)
			if n > 0 {
				select {
				case fsEvents <- struct{}{}:
				default:
				}
			}
			if errR != nil {
				return
			}
		}
	}()

	go func() {
		<-stopCh
		if wd > 0 {
			_, _ = syscall.InotifyRmWatch(fd, uint32(wd))
		}
		_ = syscall.Close(fd)
	}()

	for {
		select {
		case <-stopCh:
			return
		case <-pokeCh:
			// Brief settle for async request.complete hook
			time.Sleep(40 * time.Millisecond)
			onChange(getLogsDir())
		case <-fsEvents:
			onChange(getLogsDir())
		}
	}
}

func watchLogsFallback(stopCh <-chan struct{}, pokeCh <-chan struct{}, onChange func(dir string)) {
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
