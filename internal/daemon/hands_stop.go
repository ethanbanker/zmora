package daemon

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// The emergency stop goes to every hand at once. One that does not answer is
// named, and sent it again as soon as it does, also after a restart.

// stopAllHands returns how many commands ended, and the names of the hands that
// did not answer.
func (e *Engine) stopAllHands(ctx context.Context) (stopped int, missed []string) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, h := range e.allHands() {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			n, err := h.Client.StopAll(ctx)
			mu.Lock()
			defer mu.Unlock()
			e.hands.mu.Lock()
			defer e.hands.mu.Unlock()
			if err != nil {
				e.hands.unstopped[h.ID] = true
				missed = append(missed, h.Name)
				return
			}
			delete(e.hands.unstopped, h.ID)
			stopped += n
		})
	}
	wg.Wait()
	e.hands.mu.Lock()
	e.hands.stopSent = true
	e.hands.mu.Unlock()
	sort.Strings(missed)
	return stopped, missed
}

// errUnstopped names the hands a command may still run on.
func errUnstopped(missed []string) error {
	return fmt.Errorf("nothing new will start, but these hands did not answer, so a command may still be running there: %s. "+
		"Each is stopped as soon as it answers again", strings.Join(missed, ", "))
}

// stopTheRest sends the stop to the hands it has not reached yet. A start under
// the stop counts every hand as not reached.
func (e *Engine) stopTheRest(ctx context.Context) {
	b := e.hands
	if e.Halted() == nil {
		b.mu.Lock()
		clear(b.unstopped)
		b.mu.Unlock()
		return
	}
	var wg sync.WaitGroup
	for _, h := range e.allHands() {
		b.mu.Lock()
		todo := b.unstopped[h.ID] || !b.stopSent
		b.mu.Unlock()
		if !todo {
			continue
		}
		wg.Go(func() {
			c, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, err := h.Client.StopAll(c)
			cancel()
			b.mu.Lock()
			defer b.mu.Unlock()
			if err != nil {
				b.unstopped[h.ID] = true
			} else {
				delete(b.unstopped, h.ID)
			}
		})
	}
	wg.Wait()
	b.mu.Lock()
	b.stopSent = true
	b.mu.Unlock()
}
