package log

import (
	"testing"
	"time"
)

// The benchmarks up to BenchmarkProcessRecords measure the producer path: the
// record, its place in the queue, and drop accounting. File writes complete
// asynchronously in the processor and are not attributed to their iterations.

// BenchmarkLoggerInfo measures the default raw-format path.
func BenchmarkLoggerInfo(b *testing.B) {
	logger, _ := newTestLogger(b)

	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		logger.Info("benchmark message", i)
	}
}

// BenchmarkLoggerTxt measures enqueueing with txt output selected.
func BenchmarkLoggerTxt(b *testing.B) {
	logger, _ := newTestLogger(b)

	cfg := logger.GetConfig()
	cfg.Format = "txt"
	mustNoErr(b, logger.ApplyConfig(cfg), "ApplyConfig")

	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		logger.Info("benchmark message", i)
	}
}

// BenchmarkLoggerJSON measures the json path with key/value arguments.
func BenchmarkLoggerJSON(b *testing.B) {
	logger, _ := newTestLogger(b)

	cfg := logger.GetConfig()
	cfg.Format = "json"
	mustNoErr(b, logger.ApplyConfig(cfg), "ApplyConfig")

	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		logger.Info("benchmark message", i, "key", "value")
	}
}

// BenchmarkLoggerStructured measures enqueueing and snapshotting structured maps.
func BenchmarkLoggerStructured(b *testing.B) {
	logger, _ := newTestLogger(b)

	cfg := logger.GetConfig()
	cfg.Format = "json"
	mustNoErr(b, logger.ApplyConfig(cfg), "ApplyConfig")

	fields := map[string]any{
		"user_id": 123,
		"action":  "benchmark",
		"value":   42.5,
	}

	b.ReportAllocs()
	for b.Loop() {
		logger.LogStructured(LevelInfo, "benchmark", fields)
	}
}

// BenchmarkLoggerSanitized measures enqueueing with PolicyTxt selected;
// sanitizer CPU work runs asynchronously and is benchmarked in its own package.
func BenchmarkLoggerSanitized(b *testing.B) {
	logger, _ := newTestLogger(b)

	cfg := logger.GetConfig()
	cfg.Format = "txt"
	cfg.Sanitization = PolicyTxt
	mustNoErr(b, logger.ApplyConfig(cfg), "ApplyConfig")

	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		logger.Info("benchmark message", i)
	}
}

// BenchmarkConcurrentLogging measures contention on the shared queue.
func BenchmarkConcurrentLogging(b *testing.B) {
	logger, _ := newTestLogger(b)

	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			logger.Info("concurrent", i)
			i++
		}
	})
}

// BenchmarkProcessRecords measures the processor's side, which the producer
// benchmarks above do not see: formatting, the path check and the write, for
// records that come one at a time and for bursts that share their writes.
// Stamps advance by step to stand for a logging rate.
func BenchmarkProcessRecords(b *testing.B) {
	for _, bc := range []struct {
		name  string
		burst int64
		step  time.Duration
	}{{"rate=100/s", 1, 10 * time.Millisecond}, {"rate=1k/s", 1, time.Millisecond}, {"burst=64", 64, 0}} {
		b.Run(bc.name, func(b *testing.B) {
			l := NewLogger()
			c := DefaultConfig()
			c.EnableConsole = false
			c.EnableFile = true
			c.Directory = b.TempDir()
			c.Format = "txt"
			c.MaxSizeKB, c.MaxTotalSizeKB = 0, 0
			mustNoErr(b, l.ApplyConfig(c), "ApplyConfig") // not started: the benchmark is the processor
			b.Cleanup(func() { _ = l.Shutdown() })
			q := ownQueue(l, bc.burst)
			args := []any{"benchmark message", 42}
			ts := time.Now()
			b.ReportAllocs()
			for n := int64(1); b.Loop(); n++ {
				r := newRecord(l.getFlags(), LevelInfo, args)
				ts = ts.Add(bc.step)
				r.TimeStamp = ts
				if !q.push(r) {
					b.Fatal("queue full")
				}
				if n%bc.burst == 0 {
					l.processRecords(q, true)
				}
			}
		})
	}
}
