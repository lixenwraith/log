package log

import "sync/atomic"

// queueClosed is the bit of queue.tail that refuses producers
const queueClosed uint64 = 1 << 63

// queue is a bounded FIFO from any number of producers to the processor. No
// producer waits, for the processor or for another producer: one CAS claims a
// place, or the record is refused. It holds pointers to records used again, so
// an empty queue costs a word a place.
type queue struct {
	limit  int64
	ring   []atomic.Pointer[logRecord] // a power of two long; nil until its producer stores there
	spares atomic.Pointer[spares]      // records for another use; nil once the processor ended
	wake   chan struct{}               // a token once the resting processor has a record
	asleep atomic.Bool                 // the processor rests: the next producer sends a token

	// A cache line each, apart from what a push only reads: what producers
	// write, and what the processor writes for every record
	_    [64]byte
	tail atomic.Uint64 // position of the next claim, and queueClosed
	seen atomic.Uint64 // head as a producer last read it, never ahead of it
	_    [48]byte
	head atomic.Uint64 // position of the next record to process
	_    [56]byte
}

func newQueue(limit int64) *queue {
	size := int64(1)
	for size < limit {
		size *= 2
	}
	q := &queue{limit: limit, ring: make([]atomic.Pointer[logRecord], size), wake: make(chan struct{}, 1)}
	q.spares.Store(new(spares))
	return q
}

func (q *queue) place(at uint64) *atomic.Pointer[logRecord] {
	return &q.ring[at&uint64(len(q.ring)-1)]
}

// push hands r over to the processor, or reports false when the queue is full
// or closed. Safe for concurrent use.
func (q *queue) push(r *logRecord) bool {
	for {
		at := q.tail.Load()
		if q.refuses(at) {
			return false
		}
		if q.tail.CompareAndSwap(at, at+1) {
			q.place(at).Store(r)
			q.rouse()
			return true
		}
	}
}

// refuses reports whether a producer that read tail finds the queue closed or
// full. A tail grown stale may pass, and its claim then fails.
func (q *queue) refuses(tail uint64) bool {
	if tail&queueClosed != 0 {
		return true
	}
	seen := q.seen.Load()
	if int64(tail-seen) < q.limit {
		return false
	}
	head := q.head.Load()
	if head != seen {
		q.seen.Store(head)
	}
	return int64(tail-head) >= q.limit
}

// close refuses every later push; the records claimed before are processed
func (q *queue) close() { q.tail.Or(queueClosed) }

// rouse sends the processor the token it rests for, once
func (q *queue) rouse() {
	if q.asleep.Load() && q.asleep.CompareAndSwap(true, false) {
		q.signal()
	}
}

func (q *queue) signal() {
	select {
	case q.wake <- struct{}{}:
	default: // one is there
	}
}

// end is the position after the last claim. It, next, take and rest are the
// processor's alone.
func (q *queue) end() uint64 { return q.tail.Load() &^ queueClosed }

// next takes the oldest record; nil when there is none, or when the producer
// that claimed its place has yet to store it. The place is emptied before head
// frees it for another claim.
func (q *queue) next() *logRecord {
	at := q.head.Load()
	p := q.place(at)
	r := p.Load()
	if r != nil {
		p.Store(nil)
		q.head.Store(at + 1)
	}
	return r
}

// take is next where head is short of end: it waits for the producer that has
// claimed the place and is about to store its record
func (q *queue) take() *logRecord {
	for {
		if r := q.next(); r != nil {
			return r
		}
		q.rest()
		<-q.wake
	}
}

// rest asks for a token in wake: at once when a record is there, else from the
// producer that stores the next one
func (q *queue) rest() {
	q.asleep.Store(true)
	if q.place(q.head.Load()).Load() != nil {
		q.rouse()
	}
}

// keptRecords bounds the records a queue keeps for another use
const keptRecords = 256

// spares keeps processed records for another use, so that a call allocates only
// what its arguments take while the processor keeps up: a bounded ring any
// goroutine puts to and takes from; none waits. A sync.Pool would search the
// share of every CPU, and with 64 of them a call takes twice as long.
type spares struct {
	places [keptRecords]struct {
		laps   atomic.Uint64 // twice the laps gone through here, plus one while record is there
		record *logRecord
	}
	_    [64]byte
	kept atomic.Uint64 // position of the next keep
	_    [56]byte
	took atomic.Uint64 // position of the next take
	_    [56]byte
}

// take returns a record of an earlier use, nil when none is there
func (s *spares) take() *logRecord {
	for {
		at := s.took.Load()
		p, full := &s.places[at%keptRecords], at/keptRecords*2+1
		laps := p.laps.Load()
		if laps < full {
			return nil
		}
		if laps == full && s.took.CompareAndSwap(at, at+1) {
			r := p.record
			p.record = nil
			p.laps.Store(full + 1)
			return r
		}
	}
}

// keep puts r by for another use, unless there is no room
func (s *spares) keep(r *logRecord) {
	for {
		at := s.kept.Load()
		p, empty := &s.places[at%keptRecords], at/keptRecords*2
		laps := p.laps.Load()
		if laps < empty {
			return
		}
		if laps == empty && s.kept.CompareAndSwap(at, at+1) {
			p.record = r
			p.laps.Store(empty + 1)
			return
		}
	}
}

// record returns an empty record, a spare one if there is one
func (q *queue) record() *logRecord {
	if s := q.spares.Load(); s != nil {
		if r := s.take(); r != nil {
			return r
		}
	}
	return new(logRecord)
}

// maxKeptArgs bounds the args a record keeps room for between uses
const maxKeptArgs = 64

// free clears r, so that nothing it referred to is held, for another use
func (q *queue) free(r *logRecord) {
	clear(r.Args)
	kept := r.Args[:0]
	if cap(kept) > maxKeptArgs {
		kept = nil
	}
	*r = logRecord{Args: kept, pcs: r.pcs[:0]}
	if s := q.spares.Load(); s != nil {
		s.keep(r)
	}
}

// dropSpares leaves the spare records to the garbage collector
func (q *queue) dropSpares() {
	for s := q.spares.Load(); s.take() != nil; {
	}
}
