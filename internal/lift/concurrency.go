package lift

import (
	"sync"
	"sync/atomic"
)

// builtinConcurrency is how many model requests one Lift keeps in flight when
// nothing says otherwise. It is high enough that a short spec is read in about
// the time of its slowest paragraph, and low enough to stay inside the rate
// limits hosted models usually apply to a single key.
const builtinConcurrency = 8

// defaultConcurrency is the process-wide override of builtinConcurrency; zero
// means "use builtinConcurrency".
var defaultConcurrency atomic.Int64

// SetDefaultConcurrency replaces the number of model requests a Lift keeps in
// flight when its Options.Concurrency is zero. It is process-wide: a command
// sets it once at startup from its own configuration. Zero or a negative value
// restores the built-in default; one makes every Lift strictly sequential.
func SetDefaultConcurrency(n int) {
	if n < 0 {
		n = 0
	}
	defaultConcurrency.Store(int64(n))
}

// DefaultConcurrency reports the number of model requests a Lift keeps in
// flight when its Options.Concurrency is zero.
func DefaultConcurrency() int {
	if n := int(defaultConcurrency.Load()); n > 0 {
		return n
	}
	return builtinConcurrency
}

// slots caps the model requests and solver runs in flight during one Lift. A
// nil slots imposes no cap, which is what a sequential Lift uses.
type slots chan struct{}

func (s slots) acquire() {
	if s != nil {
		s <- struct{}{}
	}
}

func (s slots) release() {
	if s != nil {
		<-s
	}
}

// forEachInOrder calls fn(i) for every i in [0, n) on up to `workers`
// goroutines and returns once every call it started has returned. Indices are
// handed out in increasing order, and none is handed out after some call has
// returned true. With one worker it is therefore a plain loop with an early
// exit: fn(0), fn(1), … in order, stopping after the first true.
//
// fn must confine its writes to state owned by index i. Callers get a
// deterministic result by having each call record its outcome in slot i and
// reading the slots in index order afterwards, never in completion order.
func forEachInOrder(n, workers int, fn func(i int) (stop bool)) {
	if workers > n {
		workers = n
	}
	if workers <= 1 {
		for i := 0; i < n; i++ {
			if fn(i) {
				return
			}
		}
		return
	}

	var (
		mu      sync.Mutex
		next    int
		stopped bool
		wg      sync.WaitGroup
	)
	take := func() (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		if stopped || next >= n {
			return 0, false
		}
		i := next
		next++
		return i, true
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i, ok := take()
				if !ok {
					return
				}
				if fn(i) {
					mu.Lock()
					stopped = true
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
}
