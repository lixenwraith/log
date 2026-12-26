package log

import (
	"io"
	"os"
	"time"

	"github.com/lixenwraith/log/formatter"
)

const (
	// A batch is written at this size though more records wait: a longer write
	// costs hardly less a byte, and the count bounds what tiny records take
	batchBytes   = 32 << 10
	batchRecords = 512
	// The records after which the processor looks at its timers and requests are
	// a batch's at most, or these few with a console, which may be slow
	consoleRecords = 4
)

// processLogs is the main log processing loop running in a separate goroutine.
// Exits on stop, draining queued records first. No panic recovery: a fault
// here is fatal by design and is surfaced by the host's spawner.
func (l *Logger) processLogs(r *run) {
	defer func() {
		// After a fault nobody takes what is queued: it is dropped, as is what
		// comes later. Closed and empty, the ring has no producer left.
		r.close()
		for r.head.Load() != r.end() {
			r.free(r.take())
			l.handleFailedSend()
		}
		r.ring = nil
		r.spares.Store(nil)
		l.dir, l.batch, l.names = dirUsage{}, batch{}, nil
		l.state.ProcessorExited.Store(true)
		close(r.done)
	}()

	timers := l.setupProcessingTimers()
	defer l.stopProcessingTimers(timers)

	l.load.since = time.Now()
	l.performDiskCheck()
	l.handleHeartbeat() // the first set at once, not a tick later

	for {
		l.armFlush(timers)
		r.rest()
		select {
		case <-r.stop:
			l.checkLogPath(time.Now())
			l.processRecords(r.queue, true)
			l.processorErr = l.performSync()
			return

		case <-r.wake:
			l.processRecords(r.queue, false)

		case <-timers.flushTimer.C:
			timers.flushArmed = false
			l.handleFlushTick()

		case <-timers.diskCheckChan:
			l.handleDiskTick(r.queue, timers)

		case request := <-r.flush:
			l.handleFlushRequest(r.queue, request)

		case request := <-r.lines:
			l.processRecords(r.queue, true) // those logged before it
			request.done <- l.writeLines(request.data)

		case <-timers.retentionChan:
			l.handleRetentionCheck()

		case <-timers.heartbeatChan:
			l.handleHeartbeat()
		}
	}
}

// processRecords processes records in batches: with all, every one queued when
// it is called, waiting for a producer that has claimed a place and is about to
// store its record; without, a turn's worth at most, one write to the file, and
// such a record is left to its producer's token. So producers that keep the
// queue full hold up neither a Flush nor a timer.
func (l *Logger) processRecords(q *queue, all bool) {
	end, wrote := q.end(), l.dir.wrote
	if !all {
		turn := uint64(batchRecords)
		if l.getConfig().EnableConsole {
			turn = consoleRecords
		}
		end = min(end, q.head.Load()+turn)
	}
	for q.head.Load() != end && (all || l.dir.wrote == wrote) {
		r := q.next()
		if r == nil {
			if !all {
				break
			}
			r = q.take()
		}
		l.processLogRecord(r)
		q.free(r)
	}
	l.writeBatch()
	if cap(l.batch.buf) > 4*batchBytes {
		l.batch.buf = nil // a rare large record's is not held
	}
}

// handleFlushRequest also reattaches a replaced log path before draining, so a
// Flush is a deterministic point to follow an external rotation
func (l *Logger) handleFlushRequest(q *queue, request flushRequest) {
	l.checkLogPath(time.Now())
	l.processRecords(q, true)
	request.done <- l.performSync()
}

// processLogRecord formats a record, writes it to the console, and adds it to
// the batch that writeBatch writes to the file
func (l *Logger) processLogRecord(record *logRecord) {
	c := l.getConfig()
	// Follow the log path when the file was replaced, removed or resized. Before
	// the disk gate: removing the file is how an operator frees the space.
	if c.EnableFile && record.TimeStamp.Sub(l.watch.checkedAt) >= pathCheckInterval {
		l.writeBatch()
		l.checkLogPath(record.TimeStamp)
	}
	// A low disk stops the file alone: the console still gets the record, and
	// with it the notice that the disk is low
	toFile := c.EnableFile && l.state.DiskStatusOK.Load()
	if c.EnableFile && !toFile && !c.EnableConsole {
		l.handleFailedSend()
		return
	}

	// The host's own code, a writer or a value's method, may stall or end the
	// process: the records before this one are written ahead of it
	b := &l.batch
	if len(b.marks) > 0 && (c.EnableConsole || callsHost(record.Args)) {
		l.writeBatch()
	}
	if b.buf == nil {
		b.buf = make([]byte, 0, 1024) // a record's worth at once, not in steps
	}
	start := len(b.buf)
	f := l.formatter.Load().(*formatter.Formatter)
	b.buf = f.AppendFormatCtx(
		b.buf,
		record.Ctx,
		record.Flags,
		record.TimeStamp,
		record.Level,
		l.traceNames(record.pcs),
		record.Args,
	)
	failed := c.EnableConsole && !l.writeConsole(c, record.Level, b.buf[start:])
	if toFile {
		start, toFile = l.makeRoom(c, start, len(b.buf), record.TimeStamp)
	}

	switch {
	case toFile:
		b.marks = append(b.marks, mark{
			start: start, end: len(b.buf),
			line: record.Flags&FlagRaw == 0, counted: !record.heartbeat, failed: failed,
		})
		if len(b.buf) >= batchBytes || len(b.marks) >= batchRecords {
			l.writeBatch()
		}
		return
	case c.EnableFile || failed:
		l.handleFailedSend()
	case !record.heartbeat:
		l.state.TotalLogsProcessed.Add(1)
	}
	b.buf = b.buf[:start]
}

// callsHost reports whether formatting args may call a method of the host's
func callsHost(args []any) bool {
	for _, arg := range args {
		switch arg.(type) {
		case nil, string, []byte, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr,
			float32, float64, time.Time, time.Duration:
		default:
			return true
		}
	}
	return false
}

// writeConsole writes one record to the console and reports whether it took it
func (l *Logger) writeConsole(c *Config, level int64, record []byte) bool {
	target, _ := l.state.StdoutWriter.Load().(*sink)
	if target == nil {
		return true
	}
	writer := target.w
	if c.ConsoleTarget == "split" && level >= LevelWarn {
		writer = target.warn
	}
	n, err := writer.Write(record)
	if err == nil && n != len(record) {
		err = io.ErrShortWrite
	}
	if err != nil {
		l.internalLog("failed to write to console: %v\n", err)
	}
	return err == nil
}

// makeRoom rotates the file when the record from start to end of the batch, its
// last and stamped at, would take it past its size; the records before it are
// written first. It returns where the record starts now, and whether there is a
// file for it.
func (l *Logger) makeRoom(c *Config, start, end int, at time.Time) (int, bool) {
	b, w := &l.batch, &l.watch
	maxSize := c.MaxSizeKB * sizeMultiplier
	// Decided on the size read from the file, which an external edit makes
	// stale; an empty file is never rotated
	fits := func() bool {
		size := l.state.CurrentSize.Load()
		return maxSize <= 0 || size+int64(start) == 0 || size+int64(end) <= maxSize
	}
	file := l.openFile()
	if file != nil && fits() {
		return start, true
	}
	// A failed rotation is tried again after rotateRetryInterval
	if time.Now().Before(w.retryAt) {
		return start, file != nil
	}

	if start > 0 {
		record := b.buf[start:]
		b.buf = b.buf[:start]
		l.writeBatch()
		b.buf, start, end = append(b.buf, record...), 0, len(record)
	}
	if l.openFile() != nil {
		l.checkLogPath(at)
	}
	if l.openFile() == nil || !fits() {
		// Reported when its error is new
		if err := l.rotateLogFile(); err == nil {
			w.failed = ""
		} else if w.retryAt = time.Now().Add(rotateRetryInterval); err.Error() != w.failed {
			w.failed = err.Error()
			l.internalLog("failed to rotate log file, trying again: %v\n", err)
		}
	}
	return start, l.openFile() != nil
}

// writeBatch writes the batch to the file
func (l *Logger) writeBatch() {
	buf, marks := l.batch.buf, l.batch.marks
	if len(marks) == 0 {
		return
	}
	// Emptied first: whatever faults below, no record is written twice
	l.batch = batch{buf: buf[:0], marks: marks[:0]}
	l.writeRecords(buf, marks)
}

// writeRecords writes the records marked in buf to the file and counts them.
// What a failed write leaves is tried once more after a disk check, which may
// make room for it: records still not whole in the file are dropped, lines
// asked after are cut off it again, and the error is why.
func (l *Logger) writeRecords(buf []byte, marks []mark) (err error) {
	w := &l.watch
	at := 0        // the next byte of buf to write
	defer func() { // also where the host's error handler faults
		w.torn = w.torn || len(marks) > 0 && at > marks[0].start
		for _, m := range marks {
			if !m.asked {
				l.handleFailedSend()
			}
		}
	}()
	for try := 0; try < 2 && len(marks) > 0; try++ {
		file := l.openFile()
		if file == nil {
			err = errNoFile
			break
		}
		if w.counted != file { // another one, where a record torn in the last starts over
			w.counted, w.records, w.torn = file, 0, endsTorn(file)
			at = marks[0].start
		} else if w.torn || at > marks[0].start {
			// Emptied since, as an operator makes room: no line is left to end or go on with
			if info, err := file.Stat(); err == nil && info.Size() == 0 {
				w.torn, at = false, marks[0].start
			}
		}
		out, ended := buf[at:], w.torn && marks[0].line
		if ended { // the torn line, in the same write; a frame of Write's gets no byte
			out = append([]byte{'\n'}, out...)
		}
		var n int
		n, err = file.Write(out)
		at += n
		if n > 0 {
			w.torn = false
			if ended {
				at--
			}
		}
		marks = l.countWritten(n, marks, at)
		if err == nil || len(marks) == 0 {
			break
		}
		asked := marks[0].asked
		if try > 0 { // told and looked at once
			if asked && l.takeBack(file, int64(at)) {
				at = 0
			}
			break
		}
		if !asked {
			l.internalLog("failed to write to log file: %v\n", err)
		}
		l.performDiskCheck()
	}
	if l.load.bytes > reactiveCheckThresholdBytes {
		l.performDiskCheck()
	}
	return err
}

// writeLines writes data in a write of its own, or says why the file has none of it
func (l *Logger) writeLines(data []byte) error {
	now := time.Now()
	if now.Sub(l.watch.checkedAt) >= pathCheckInterval {
		l.checkLogPath(now)
	}
	// Its caller tries again, and finds the room as soon as there is some
	if !l.state.DiskStatusOK.Load() && !l.performDiskCheck() {
		return fmtErrorf("log directory full or disk space low")
	}
	if _, ok := l.makeRoom(l.getConfig(), 0, len(data), now); !ok {
		return errNoFile
	}
	if err := l.writeRecords(data, []mark{{end: len(data), line: true, counted: true, asked: true}}); err != nil {
		return fmtErrorf("failed to write to log file: %w", err)
	}
	return nil
}

// takeBack cuts off file the n bytes that a failed write left at its end, and
// reports whether it did: not where the size says another program wrote there
func (l *Logger) takeBack(file *os.File, n int64) bool {
	size := l.state.CurrentSize.Load()
	info, err := file.Stat()
	if err != nil || info.Size() != size || file.Truncate(size-n) != nil {
		return false
	}
	l.state.CurrentSize.Add(-n)
	l.load.bytes -= n
	l.dir.wrote -= n
	return true
}

// countWritten accounts for n bytes written, up to byte at of the batch, and
// returns the marks of the records not yet whole in the file
func (l *Logger) countWritten(n int, marks []mark, at int) []mark {
	w := &l.watch
	if n > 0 {
		w.unsynced = true
	}
	l.state.CurrentSize.Add(int64(n))
	l.load.bytes += int64(n)
	l.dir.wrote += int64(n)

	var processed uint64
	for len(marks) > 0 && marks[0].end <= at {
		w.records++
		l.load.records++
		if marks[0].failed {
			l.handleFailedSend()
		} else if marks[0].counted {
			processed++
		}
		marks = marks[1:]
	}
	l.state.TotalLogsProcessed.Add(processed)
	return marks
}

// armFlush starts the flush interval once a write waits for its periodic sync,
// so that an idle logger runs no timer
func (l *Logger) armFlush(timers *TimerSet) {
	if !timers.flushArmed && l.watch.unsynced && l.getConfig().EnablePeriodicSync {
		timers.flushArmed = true
		timers.flushTimer.Reset(timers.flushInterval)
	}
}

// handleDiskTick checks the limits, and lets go of what logging took where
// nothing was written since the last check: the buffer and the spare records
func (l *Logger) handleDiskTick(q *queue, timers *TimerSet) {
	load := l.load
	if l.performDiskCheck() {
		l.adjustDiskCheckInterval(timers, load.since, load.records)
	}
	if load.records == 0 {
		l.batch = batch{}
		q.dropSpares()
	}
}

// handleFlushTick syncs a file written since its last successful sync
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
