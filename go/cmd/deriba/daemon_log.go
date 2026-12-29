package main

// This file opens, rotates and reads the daemon log, which contains the standard output and the standard
// error of the daemon.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
)

// maximumDaemonLogBytes is the size above which the daemon log is rotated. The running daemon uses the same
// limit (DaemonLogRotation).
const maximumDaemonLogBytes = 4 * 1024 * 1024

// openDaemonLog opens the daemon log for appending. A rotation truncates the log while other programs still
// have it open. With O_APPEND, their next writes go to the new end of the file.
func openDaemonLog(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
}

// rotateFullDaemonLog copies the daemon log to the same path with the suffix .1 and truncates it if it is
// larger than maximumDaemonLogBytes. The running daemon rotates its log itself (DaemonLogRotation). However,
// if the daemon cannot start, for example because of an error in the configuration, launchd starts it again
// every 10 seconds, and each start writes to the log.
func rotateFullDaemonLog(path string) error {
	daemonLog, err := os.Open(path)
	if err != nil {
		return err
	}
	defer daemonLog.Close()
	if fileSizeBytes(daemonLog) <= maximumDaemonLogBytes {
		return nil
	}
	previousLog, err := os.OpenFile(path+".1", os.O_CREATE|os.O_TRUNC|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, copyError := io.Copy(previousLog, daemonLog)
	err = errors.Join(copyError, previousLog.Close())
	if err != nil {
		return fmt.Errorf("copying %s failed: %w", path, err)
	}
	return os.Truncate(path, 0)
}

// fileSizeBytes returns 0 if the size is unknown.
func fileSizeBytes(file *os.File) int64 {
	information, err := file.Stat()
	if err != nil {
		return 0
	}
	return information.Size()
}

// maximumEarlyExitLogLines is the maximum number of log lines that `deriba start` prints if the daemon exits
// during its start.
const maximumEarlyExitLogLines = 10

// lastLogLines returns the last non-empty lines after offsetBytes in the log, up to maximumEarlyExitLogLines.
// If the log cannot be read, it returns nil, because the caller reports the failure even without these lines.
func lastLogLines(path string, offsetBytes int64) []string {
	content, err := os.ReadFile(path)
	if err != nil || offsetBytes > int64(len(content)) {
		return nil
	}
	var lines []string
	for line := range strings.SplitSeq(string(content[offsetBytes:]), "\n") {
		trimmed := strings.TrimRight(line, " \t\r")
		if trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines[max(len(lines)-maximumEarlyExitLogLines, 0):]
}
