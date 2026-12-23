package log

import (
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// TestStartStopLifecycle verifies stop/restart transitions and processor liveness.
func TestStartStopLifecycle(t *testing.T) {
	logger, _ := newTestLogger(t)

	isTrue(t, logger.state.Started.Load(), "Started after setup")
	isFalse(t, logger.state.ProcessorExited.Load(), "processor must be running")

	mustNoErr(t, logger.Stop(), "Stop")
	isFalse(t, logger.state.Started.Load(), "Started after Stop")
	isTrue(t, logger.state.ProcessorExited.Load(), "Stop must join the processor")
	isTrue(t, logger.state.run.Load().ring == nil, "a stopped logger holds no queue")

	mustNoErr(t, logger.Start(), "restart")
	isTrue(t, logger.state.Started.Load(), "Started after restart")
	isFalse(t, logger.state.ProcessorExited.Load(), "processor must be running after restart")
}

// TestStartStopIdempotence verifies repeated Start/Stop calls are no-ops.
func TestStartStopIdempotence(t *testing.T) {
	t.Run("start already started", func(t *testing.T) {
		logger, _ := newTestLogger(t)
		noErr(t, logger.Start(), "redundant Start")
		isTrue(t, logger.state.Started.Load(), "Started")
	})

	t.Run("stop already stopped", func(t *testing.T) {
		logger, _ := newTestLogger(t)
		mustNoErr(t, logger.Stop(), "first Stop")
		noErr(t, logger.Stop(), "redundant Stop")
		isFalse(t, logger.state.Started.Load(), "Started")
	})
}

// TestStopReconfigureRestart verifies a format change applied while stopped
// takes effect on restart, appending to the same file.
func TestStopReconfigureRestart(t *testing.T) {
	tmpDir := t.TempDir()
	logger := NewLogger()

	cfg := DefaultConfig()
	cfg.Directory = tmpDir
	cfg.EnableConsole = false
	cfg.EnableFile = true
	cfg.Format = "txt"
	cfg.ShowTimestamp = false
	cfg.FlushIntervalMs = 10
	mustNoErr(t, logger.ApplyConfig(cfg), "ApplyConfig txt")
	mustNoErr(t, logger.Start(), "Start")

	logger.Info("first message")
	mustNoErr(t, logger.Flush(time.Second), "Flush")
	mustNoErr(t, logger.Stop(), "Stop")

	cfg2 := logger.GetConfig()
	cfg2.Format = "json"
	mustNoErr(t, logger.ApplyConfig(cfg2), "ApplyConfig json")
	mustNoErr(t, logger.Start(), "restart")

	logger.Info("second message")
	mustNoErr(t, logger.Shutdown(time.Second), "Shutdown")

	content := readLog(t, tmpDir)
	contains(t, content, `INFO "first message"`, "record from txt configuration")
	contains(t, content, `"fields":["second message"]`, "record from json configuration")
}

// A restart from ApplyConfig waits out a drain far longer than Stop's default
// timeout, rather than failing and leaving the logger stopped
func TestRestartWaitsOutASlowDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLogger()
		mustNoErr(t, l.ApplyConfig(DefaultConfig()), "ApplyConfig")
		w := &blockedWriter{entered: make(chan struct{}), release: make(chan struct{})}
		l.state.StdoutWriter.Store(&sink{w: w})
		mustNoErr(t, l.Start(), "Start")
		l.Info("slow")
		<-w.entered
		done := make(chan error, 1)
		go func() { done <- l.ApplyConfigString("buffer_size=10") }()
		synctest.Sleep(time.Second) // five times Stop's default of 200 ms
		close(w.release)
		mustNoErr(t, <-done, "restart")
		isTrue(t, l.state.Started.Load(), "running again")
		mustNoErr(t, l.Shutdown(time.Second), "Shutdown")
	})
}

// A record emitted while ApplyConfig restarts the processor finds no queue: it
// is counted as dropped, not lost unseen
func TestRecordsDuringARestartCountAsDropped(t *testing.T) {
	l := NewLogger()
	mustNoErr(t, l.ApplyConfig(DefaultConfig()), "ApplyConfig")
	w := &blockedWriter{entered: make(chan struct{}), release: make(chan struct{})}
	l.state.StdoutWriter.Store(&sink{w: w})
	mustNoErr(t, l.Start(), "Start")
	l.Info("slow")
	<-w.entered
	done := make(chan error, 1)
	go func() { done <- l.ApplyConfigString("buffer_size=10") }()
	mustEventually(t, time.Second, "restart began", func() bool { return !l.state.Started.Load() })
	l.Info("during the restart")
	equal(t, l.Dropped(), uint64(1), "dropped during the restart")
	close(w.release)
	mustNoErr(t, <-done, "restart")
	mustNoErr(t, l.Stop(time.Second), "Stop")
	l.Info("while stopped")
	equal(t, l.Dropped(), uint64(1), "a stopped logger counts nothing")
	mustNoErr(t, l.Shutdown(time.Second), "Shutdown")
}

// hostValue runs the host's code as it is formatted
type hostValue func()

func (v hostValue) String() string { v(); return "host" }

// As the host's code runs, a value's method, a console writer or an error
// handler, the records ahead are in the file: code that stalls, or ends the
// process, takes none with it
func TestRecordsAreInTheFileBeforeHostCodeRuns(t *testing.T) {
	for _, host := range []string{"value", "console", "error handler"} {
		t.Run(host, func(t *testing.T) {
			l, dir := NewLogger(), t.TempDir()
			c := DefaultConfig()
			c.EnableConsole, c.EnableFile, c.Directory = host == "console", true, dir
			mustNoErr(t, l.ApplyConfig(c), "ApplyConfig") // not started: the test is the processor
			defer l.Shutdown()
			q, file := ownQueue(l, 10), l.openFile().Name()
			var seen string
			look := func() {
				data, err := os.ReadFile(file)
				noErr(t, err, "read")
				seen = string(data)
			}
			l.watch.checkedAt = time.Now().Add(time.Hour) // no path check but the third record's
			for _, msg := range []string{"first", "second"} {
				l.sendLogRecord(newRecord(l.getFlags(), LevelInfo, []any{msg}))
			}
			third := newRecord(l.getFlags(), LevelInfo, []any{"third"})
			switch host {
			case "value":
				third.Args[0] = hostValue(look)
			case "console":
				l.SetConsoleWriter(writerFunc(func(p []byte) (int, error) {
					if string(p) == "third\n" {
						look()
					}
					return len(p), nil
				}))
			case "error handler": // the third record is due a path check, which finds a directory
				third.TimeStamp = l.watch.checkedAt.Add(pathCheckInterval)
				mustNoErr(t, os.Rename(file, file+".1"), "mv")
				mustNoErr(t, os.Mkdir(file, 0o700), "mkdir")
				file += ".1"
				l.SetErrorHandler(func(string) { look() })
			}
			l.sendLogRecord(third)
			l.sendLogRecord(newRecord(l.getFlags(), LevelInfo, []any{"fourth"}))
			l.processRecords(q, true)
			equal(t, seen, "first\nsecond\n", "file as the host's code ran")
		})
	}
}

// A processor that the host's code panicked takes no record any more: those it
// held, those queued and those that follow are dropped, the one under way apart,
// and neither Flush nor Shutdown waits
func TestFaultDropsWhatNobodyWillWrite(t *testing.T) {
	for host, dropped := range map[string]uint64{"console writer": 3, "error handler": 4} {
		l := NewLogger()
		c := DefaultConfig()
		c.EnableConsole, c.EnableFile, c.Directory = host == "console writer", host == "error handler", t.TempDir()
		mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
		l.SetConsoleWriter(writerFunc(func([]byte) (int, error) { panic(host) }))
		var run func()
		l.SetSpawn(func(fn func()) { run = func() { defer func() { _ = recover() }(); fn() } })
		mustNoErr(t, l.Start(), "Start deferred processor")
		for range 3 {
			l.Info("queued")
		}
		if file := l.openFile(); file != nil { // the three are one batch, whose write fails
			noErr(t, file.Close(), "close")
			l.SetErrorHandler(func(string) { panic(host) })
		}
		run()
		l.Info("later")
		equal(t, l.Dropped(), dropped, "dropped, "+host)
		errContains(t, l.Flush(time.Minute), "processor stopped", "Flush")
		l.SetErrorHandler(func(string) {})
		_ = l.Shutdown(time.Minute) // the closed file's error
		r := l.state.run.Load()
		isTrue(t, r.ring == nil && r.spares.Load() == nil, "a processor that ended keeps no queue")
	}
}

// TestLoggingOnStoppedLogger verifies records submitted while stopped are discarded.
func TestLoggingOnStoppedLogger(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	logger.Info("this should be logged")
	mustNoErr(t, logger.Flush(time.Second), "Flush")
	mustNoErr(t, logger.Stop(), "Stop")

	logger.Warn("this should NOT be logged")
	mustNoErr(t, logger.Shutdown(time.Second), "Shutdown")

	content := readLog(t, tmpDir)
	contains(t, content, "this should be logged", "pre-stop record")
	notContains(t, content, "this should NOT be logged", "post-stop record")
}

// TestShutdownTerminalState verifies a shut down logger stays closed until a
// fresh ApplyConfig.
func TestShutdownTerminalState(t *testing.T) {
	logger, _ := newTestLogger(t)

	isTrue(t, logger.state.IsInitialized.Load(), "IsInitialized before shutdown")
	logger.Info("pre-shutdown record")
	mustNoErr(t, logger.Shutdown(2*time.Second), "Shutdown")

	isTrue(t, logger.state.ShutdownCalled.Load(), "ShutdownCalled")
	isTrue(t, logger.state.LoggerDisabled.Load(), "LoggerDisabled")
	isFalse(t, logger.state.IsInitialized.Load(), "Shutdown must de-initialize")
	isFalse(t, logger.state.Started.Load(), "Shutdown must stop")

	// Restart is impossible without a fresh ApplyConfig
	errContains(t, logger.Start(), "logger not initialized", "Start after Shutdown")
	// Logging degrades to a silent no-op rather than panicking
	logger.Info("this will not be logged")
	errContains(t, logger.Flush(time.Second), "not initialized", "Flush after Shutdown")
}

// TestShutdownEdgeCases covers uninitialized, repeated, and timed-out shutdowns.
func TestShutdownEdgeCases(t *testing.T) {
	t.Run("before init", func(t *testing.T) {
		logger := NewLogger()
		noErr(t, logger.Shutdown(), "Shutdown on uninitialized logger")
		// State must be left reusable: ApplyConfig may still follow
		isFalse(t, logger.state.ShutdownCalled.Load(), "ShutdownCalled must be rolled back")
		isFalse(t, logger.state.LoggerDisabled.Load(), "LoggerDisabled must be rolled back")
	})

	t.Run("double shutdown", func(t *testing.T) {
		logger, _ := newTestLogger(t)
		noErr(t, logger.Shutdown(), "first Shutdown")
		noErr(t, logger.Shutdown(), "second Shutdown")
	})

}

// TestFlush covers the success path and both failure modes.
func TestFlush(t *testing.T) {
	t.Run("successful", func(t *testing.T) {
		logger, tmpDir := newTestLogger(t)

		logger.Info("flush test")
		mustNoErr(t, logger.Flush(time.Second), "Flush")

		mustEventually(t, time.Second, "record written", func() bool {
			return strings.Contains(readLog(t, tmpDir), "flush test")
		})
	})

	t.Run("timeout", func(t *testing.T) {
		logger, _ := newTestLogger(t)
		errContains(t, logger.Flush(0), "timeout", "Flush")
	})

	t.Run("on stopped logger", func(t *testing.T) {
		logger, _ := newTestLogger(t)
		mustNoErr(t, logger.Stop(), "Stop")
		errContains(t, logger.Flush(time.Second), "logger not started", "Flush")
	})

	t.Run("after shutdown", func(t *testing.T) {
		logger, _ := newTestLogger(t)
		mustNoErr(t, logger.Shutdown(), "Shutdown")
		errContains(t, logger.Flush(time.Second), "not initialized", "Flush")
	})
}
