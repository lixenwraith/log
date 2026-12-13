package log

import (
	"io"
	"os"
	"time"

	"github.com/lixenwraith/log/formatter"
)

// processLogs is the main log processing loop running in a separate goroutine.
// Exits on stop, draining buffered records first. No panic recovery: a fault
// here is fatal by design and is surfaced by the host's spawner.
func (l *Logger) processLogs(ch <-chan logRecord, stop <-chan struct{}, done chan<- struct{}, flush <-chan flushRequest) {
	defer func() {
		l.state.ProcessorExited.Store(true)
		close(done)
	}()

	timers := l.setupProcessingTimers()
	defer l.stopProcessingTimers(timers)

	l.performDiskCheck()
	l.handleHeartbeat() // the first set at once, not a tick later

	// Adaptive disk check state
	var bytesSinceLastCheck int64 = 0
	var lastCheckTime = time.Now()
	var logsSinceLastCheck int64 = 0

	for {
		select {
		case <-stop:
			l.checkLogPath(time.Now(), true)
			l.drain(ch)
			l.processorErr = l.performSync()
			return

		case record := <-ch:
			bytesWritten := l.processLogRecord(record)
			if bytesWritten > 0 {
				bytesSinceLastCheck += bytesWritten
				logsSinceLastCheck++
				if bytesSinceLastCheck > reactiveCheckThresholdBytes {
					if l.performDiskCheck() {
						bytesSinceLastCheck = 0
						logsSinceLastCheck = 0
						lastCheckTime = time.Now()
					}
				}
			}

		case <-timers.flushTicker.C:
			l.handleFlushTick()

		case <-timers.diskCheckTicker.C:
			if l.performDiskCheck() {
				l.adjustDiskCheckInterval(timers, lastCheckTime, logsSinceLastCheck)
				bytesSinceLastCheck = 0
				logsSinceLastCheck = 0
				lastCheckTime = time.Now()
			}

		case request := <-flush:
			l.handleFlushRequest(ch, request)

		case <-timers.retentionChan:
			l.handleRetentionCheck()

		case <-timers.heartbeatChan:
			l.handleHeartbeat()
		}
	}
}

// drain processes every buffered record without blocking
func (l *Logger) drain(ch <-chan logRecord) {
	// A snapshot bounds the flush work even while producers keep the queue full.
	// Stop has already joined producers, so this also drains its entire queue.
	for range len(ch) {
		l.processLogRecord(<-ch)
	}
}

// handleFlushRequest also reattaches a replaced log path before draining, so a
// Flush is a deterministic point to follow an external rotation
func (l *Logger) handleFlushRequest(ch <-chan logRecord, request flushRequest) {
	l.checkLogPath(time.Now(), true)
	l.drain(ch)
	request.done <- l.performSync()
}

// processLogRecord handles individual log records and returns bytes written
func (l *Logger) processLogRecord(record logRecord) int64 {
	c := l.getConfig()
	enableFile := c.EnableFile

	// Follow the log path when the file was replaced, removed or resized. Before
	// the disk gate: removing the file is how an operator frees the space.
	now := record.TimeStamp
	if now.IsZero() {
		now = time.Now()
	}
	checked := enableFile && l.checkLogPath(now, false)
	// A low disk stops the file alone: the console still gets the record, and
	// with it the notice that the disk is low
	diskLow := enableFile && !l.state.DiskStatusOK.Load()
	if diskLow && !c.EnableConsole {
		l.handleFailedSend()
		return 0
	}

	f := l.formatter.Load().(*formatter.Formatter)
	formattedData := f.FormatCtx(
		record.Ctx,
		record.Flags,
		record.TimeStamp,
		record.Level,
		record.Trace,
		record.Args,
	)
	formattedDataLen := int64(len(formattedData))

	var consoleErr error
	if c.EnableConsole {
		if target, _ := l.state.StdoutWriter.Load().(*sink); target != nil {
			writer := target.w
			if c.ConsoleTarget == "split" && record.Level >= LevelWarn {
				writer = target.warn
			}
			n, err := writer.Write(formattedData)
			if err == nil && n != len(formattedData) {
				err = io.ErrShortWrite
			}
			consoleErr = err
			if err != nil {
				l.internalLog("failed to write to console: %v\n", err)
			}
		}
	}

	if !enableFile {
		if consoleErr != nil {
			l.handleFailedSend()
			return 0
		}
		if !record.heartbeat {
			l.state.TotalLogsProcessed.Add(1)
		}
		return formattedDataLen
	}
	if diskLow {
		l.handleFailedSend()
		return 0
	}

	// Rotation is decided on the size read from the file, which an external
	// edit makes stale, and never empties an empty file. A failed rotation is
	// tried again after rotateRetryInterval, reported when its error is new.
	open, _ := l.state.CurrentFile.Load().(*os.File)
	maxSize := c.MaxSizeKB * sizeMultiplier
	over := func() bool {
		size := l.state.CurrentSize.Load()
		return maxSize > 0 && size > 0 && size+formattedDataLen > maxSize
	}
	if w := &l.watch; (open == nil || over()) && !now.Before(w.retryAt) {
		if open != nil && !checked {
			l.checkLogPath(now, true)
			open, _ = l.state.CurrentFile.Load().(*os.File)
		}
		if open == nil || over() {
			err := l.rotateLogFile()
			if err == nil {
				w.failed = ""
			} else if w.retryAt = now.Add(rotateRetryInterval); err.Error() != w.failed {
				w.failed = err.Error()
				l.internalLog("failed to rotate log file, trying again: %v\n", err)
			}
		}
	}

	file, _ := l.state.CurrentFile.Load().(*os.File)
	if file == nil {
		l.handleFailedSend()
		return 0
	}
	n, err := file.Write(formattedData)
	if n > 0 {
		l.watch.unsynced = true
	}
	l.state.CurrentSize.Add(int64(n))
	if err != nil {
		l.internalLog("failed to write to log file: %v\n", err)
		l.handleFailedSend()
		l.performDiskCheck()
		return 0
	}
	if l.watch.counted != file {
		l.watch.counted, l.watch.records = file, 0
	}
	l.watch.records++
	if consoleErr != nil {
		l.handleFailedSend()
	} else if !record.heartbeat {
		l.state.TotalLogsProcessed.Add(1)
	}
	return int64(n)
}

// handleFlushTick syncs a file written since its last successful sync, so an
// idle logger makes no fsync calls
func (l *Logger) handleFlushTick() {
	if !l.watch.unsynced || !l.getConfig().EnablePeriodicSync {
		return
	}
	if err := l.performSync(); err != nil {
		l.internalLog("failed to sync log file: %v\n", err)
	}
}

func (l *Logger) handleRetentionCheck() {
	c := l.getConfig()
	retentionPeriodHrs := c.RetentionPeriodHrs
	retentionDur := time.Duration(retentionPeriodHrs * float64(time.Hour))

	if c.EnableFile && retentionDur > 0 {
		etPtr := l.state.EarliestFileTime.Load()
		if earliest, ok := etPtr.(time.Time); ok && !earliest.IsZero() {
			if time.Since(earliest) > retentionDur {
				if err := l.cleanExpiredLogs(earliest); err == nil {
					l.updateEarliestFileTime()
				} else {
					l.internalLog("failed to clean expired logs: %v\n", err)
				}
			}
		} else if !ok || earliest.IsZero() {
			l.updateEarliestFileTime()
		}
	}
}

// adjustDiskCheckInterval lengthens the disk check interval under a low record
// rate and shortens it under a high one, within the configured bounds
func (l *Logger) adjustDiskCheckInterval(timers *TimerSet, lastCheckTime time.Time, logsSinceLastCheck int64) {
	c := l.getConfig()
	if !c.EnableAdaptiveInterval {
		return
	}
	const targetLogsPerSecond = 100
	elapsed := max(time.Since(lastCheckTime), minWaitTime)
	logsPerSecond := float64(logsSinceLastCheck) / elapsed.Seconds()
	var factor float64
	switch {
	case logsPerSecond < targetLogsPerSecond/2:
		factor = adaptiveIntervalFactor
	case logsPerSecond > targetLogsPerSecond*2:
		factor = adaptiveSpeedUpFactor
	default:
		return
	}
	minInterval := time.Duration(c.MinCheckIntervalMs) * time.Millisecond
	maxInterval := time.Duration(c.MaxCheckIntervalMs) * time.Millisecond
	timers.diskInterval = min(max(time.Duration(float64(timers.diskInterval)*factor), minInterval), maxInterval)
	timers.diskCheckTicker.Reset(timers.diskInterval)
}
