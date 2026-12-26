package log

import (
	"io"
	"os"
	"time"

	"github.com/lixenwraith/log/formatter"
)

// Context carries caller-stamped values emitted with a record
type Context = formatter.Context

// ContextSlots is the number of correlation values a Context carries
const ContextSlots = formatter.ContextSlots

// logRecord represents a single log entry
type logRecord struct {
	heartbeat bool
	TimeStamp time.Time
	pcs       []uintptr // the frames of its trace, see callers
	Args      []any
	Ctx       Context
	Flags     int64
	Level     int64
}

// run is one processor and the queue it takes records from. Start makes one,
// so a producer or a Flush that still holds an earlier one finds it closed.
type run struct {
	*queue
	stop  chan struct{} // closed by Stop, after the queue
	done  chan struct{} // closed by the processor as it exits
	flush chan flushRequest
	lines chan linesRequest
}

// TimerSet holds all timers used in processLogs
type TimerSet struct {
	flushTimer      *time.Timer // runs only while flushArmed, see armFlush
	flushArmed      bool
	flushInterval   time.Duration
	diskCheckTicker *time.Ticker
	retentionTicker *time.Ticker
	heartbeatTicker *time.Ticker
	diskCheckChan   <-chan time.Time
	retentionChan   <-chan time.Time
	heartbeatChan   <-chan time.Time
	diskInterval    time.Duration
}

// fileWatch records which file the processor's handle refers to. Holding file
// keeps its address from being reused by a later handle. Processor only.
type fileWatch struct {
	file      *os.File    // handle info was taken from
	info      os.FileInfo // identity of file
	path      string      // log path for file; it changes only with a new file
	checkedAt time.Time   // record time of the last path check
	warned    bool        // a refused or failed reopen was reported
	unsynced  bool        // written since the last successful sync
	retryAt   time.Time   // before which a failed rotation is not tried again
	failed    string      // that failure as last reported, "" once a rotation succeeds
	counted   *os.File    // the file records and torn are of, by its latest handle
	records   uint64      // records written through counted: dropped if it is deleted over the total
	torn      bool        // it ends in an unfinished line, of a failed write or an earlier process
}

// batch gathers the file's records into one write. Processor only.
type batch struct {
	buf   []byte
	marks []mark
}

// mark is one record of the batch, and what writing it counts as
type mark struct {
	start, end int
	line       bool // it starts a line: not one of Write's
	counted    bool // one more processed: not a heartbeat
	failed     bool // the console did not take it: dropped, though the file has it
	asked      bool // of WriteLines, whose caller is told: not counted as dropped
}

// diskLoad is what was written since the last disk check that passed
type diskLoad struct {
	since   time.Time
	records int64
	bytes   int64
}

// dirUsage is the size of the cleanup scope's files as the directory last gave
// it, and what this logger wrote since. The zero value asks for a reading.
type dirUsage struct {
	read  time.Time
	size  int64
	wrote int64
}

// sink holds the console writers in one atomic.Value; warn takes split's
// warn-and-above records
type sink struct {
	w    io.Writer
	warn io.Writer
}

// flushRequest belongs to one processor generation; the buffered reply permits
// completion even when the caller has already timed out.
type flushRequest struct {
	done chan error
}

// linesRequest is a call of WriteLines, which waits for done
type linesRequest struct {
	data []byte
	done chan error
}
