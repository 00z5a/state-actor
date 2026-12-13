package generator

import "github.com/ethereum/go-ethereum/ethdb"

// stoppableIterator wraps an ethdb.Iterator with an external stop
// predicate. When shouldStop() returns true, Next() returns false
// cleanly (without touching the wrapped iterator), which mirrors
// natural exhaustion. The caller's downstream pipeline therefore
// drains and finalizes normally — no context cancellation, no Error().
//
// This is the supported shape for early termination of
// computeBinaryRootStreamingParallel and MPT Phase-2 iteration: the
// reader loop exits its for-loop, the partial stem/account is flushed,
// and the builder produces a valid state root for the processed subset.
type stoppableIterator struct {
	ethdb.Iterator
	shouldStop func() bool
	// pinned, when set, iterates from start over the entries that a stop must
	// not drop. The iterator moves on to them once shouldStop fires.
	pinned  func(start []byte) ethdb.Iterator
	stopped bool
	read    bool // Next has returned an entry
}

// Next returns false as soon as the predicate fires, or, with pinned set,
// only the pinned entries after that point. The predicate is not asked again
// once it has fired — iterators are one-shot.
func (s *stoppableIterator) Next() bool {
	if !s.stopped && s.shouldStop != nil && s.shouldStop() {
		s.stopped = true
		if s.pinned != nil {
			// start is inclusive: key+0x00 is the first key after the last one
			// read. Before the first Next, Key is not "the last one read": a
			// Pebble iterator already sits on the first key.
			var start []byte
			if s.read {
				start = append(append([]byte(nil), s.Iterator.Key()...), 0)
			}
			s.Iterator.Release()
			s.Iterator = s.pinned(start)
		}
	}
	if s.stopped && s.pinned == nil {
		return false
	}
	ok := s.Iterator.Next()
	s.read = s.read || ok
	return ok
}
