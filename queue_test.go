package log

import (
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

// What the queue accepts comes out once and in each producer's order, for any
// capacity, though its records are used again and it is closed while they push
func TestStressQueueKeepsWhatItAccepts(t *testing.T) {
	for _, limit := range []int64{1, 3, 64} {
		t.Run(strconv.FormatInt(limit, 10), func(t *testing.T) {
			const producers, each = 6, 4000
			q := newQueue(limit)
			var accepted, taken [producers][]int64
			var pushes atomic.Int64
			var wg sync.WaitGroup
			for p := range producers {
				wg.Go(func() {
					for i := range int64(each) {
						r := q.record().fill(i, int64(p), nil)
						if q.push(r) {
							accepted[p] = append(accepted[p], i)
						} else {
							q.free(r)
						}
						if pushes.Add(1) == producers*each/2 { // as Stop does
							q.close()
							q.signal()
						}
					}
				})
			}
			for closed := false; !closed || q.head.Load() != q.end(); { // as the processor does
				q.rest()
				<-q.wake
				for r := q.next(); r != nil; r = q.next() {
					taken[r.Level] = append(taken[r.Level], r.Flags)
					q.free(r)
				}
				closed = q.tail.Load()&queueClosed != 0
			}
			wg.Wait()
			isTrue(t, q.next() == nil && !q.push(new(logRecord)), "closed and drained")
			for p := range producers {
				isTrue(t, slices.Equal(taken[p], accepted[p]), "records of producer "+strconv.Itoa(p))
			}
		})
	}
}

// A record used again carries nothing of its last use, and holds nothing of its
// arguments meanwhile
func TestRecordIsUsedAgainEmpty(t *testing.T) {
	q := newQueue(1)
	r := newRecord(FlagKV, LevelError, []any{"secret", 1})
	r.heartbeat, r.Ctx, r.pcs = true, Context{Tag: "tag"}, []uintptr{1}
	args := r.Args
	q.free(r)
	isTrue(t, args[0] == nil && args[1] == nil, "arguments cleared")
	mustEqual(t, q.record(), r, "the same record")
	equal(t, len(r.Args)+len(r.pcs), 0, "arguments and frames")
	r.Args, r.pcs = nil, nil
	isTrue(t, reflect.DeepEqual(*r, logRecord{}), "empty")
}

// A drain waits for a producer that claimed a place and has yet to store its
// record there
func TestDrainWaitsForAClaimedPlace(t *testing.T) {
	l := NewLogger() // no output: the record is processed as it is formatted
	c := DefaultConfig()
	c.EnableConsole = false
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
	q := ownQueue(l, 2)
	at := q.tail.Add(1) - 1 // as push does before it stores
	drained := make(chan struct{})
	go func() { l.processRecords(q, true); close(drained) }()
	for !q.asleep.Load() {
		select {
		case <-drained:
			t.Fatal("the drain left the claimed place")
		default:
			runtime.Gosched()
		}
	}
	q.place(at).Store(newRecord(0, LevelInfo, nil))
	q.rouse()
	<-drained
	equal(t, l.state.TotalLogsProcessed.Load(), uint64(1), "processed")
}
