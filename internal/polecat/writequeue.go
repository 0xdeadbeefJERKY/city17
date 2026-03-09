package polecat

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/steveyegge/gastown/internal/config"
	"github.com/steveyegge/gastown/internal/style"
	"github.com/steveyegge/gastown/internal/workspace"
)

// DoltWriteQueue serializes Dolt write operations during batch spawning
// to prevent manifest contention ("database is read only" errors).
// It uses a counting semaphore to limit concurrent writes to a configurable
// maximum (default 2), with a timeout to prevent indefinite blocking.
type DoltWriteQueue struct {
	sem     chan struct{}
	timeout time.Duration
	mu      sync.Mutex
	pending int // number of operations waiting to acquire
	active  int // number of operations currently holding the semaphore
}

// NewDoltWriteQueue creates a write queue with the given concurrency limit and timeout.
// If maxConcurrent <= 0, defaults to 2.
// If timeout <= 0, defaults to 30s.
func NewDoltWriteQueue(maxConcurrent int, timeout time.Duration) *DoltWriteQueue {
	if maxConcurrent <= 0 {
		maxConcurrent = config.DefaultDoltMaxConcurrentWrites
	}
	if timeout <= 0 {
		timeout = config.DefaultDoltWriteQueueTimeout
	}
	return &DoltWriteQueue{
		sem:     make(chan struct{}, maxConcurrent),
		timeout: timeout,
	}
}

// NewDoltWriteQueueFromConfig creates a write queue from operational config.
// Loads config from the town root if available, falls back to defaults.
func NewDoltWriteQueueFromConfig(rigPath string) *DoltWriteQueue {
	var doltCfg *config.DoltThresholds

	townRoot, err := workspace.Find(rigPath)
	if err == nil && townRoot != "" {
		opCfg := config.LoadOperationalConfig(townRoot)
		if opCfg != nil {
			doltCfg = opCfg.GetDoltConfig()
		}
	}
	if doltCfg == nil {
		doltCfg = &config.DoltThresholds{}
	}

	return NewDoltWriteQueue(
		doltCfg.MaxConcurrentWritesV(),
		doltCfg.WriteQueueTimeoutD(),
	)
}

// Acquire acquires a write slot, blocking until one is available or the timeout
// expires. Returns a release function that MUST be called when the write
// completes (use defer). Returns an error if the timeout expires.
func (q *DoltWriteQueue) Acquire(ctx context.Context) (func(), error) {
	q.mu.Lock()
	q.pending++
	q.mu.Unlock()

	// Create a timeout context if the parent doesn't have a deadline
	timeoutCtx, cancel := context.WithTimeout(ctx, q.timeout)
	defer cancel()

	select {
	case q.sem <- struct{}{}:
		q.mu.Lock()
		q.pending--
		q.active++
		q.mu.Unlock()

		released := false
		release := func() {
			if !released {
				released = true
				<-q.sem
				q.mu.Lock()
				q.active--
				q.mu.Unlock()
			}
		}
		return release, nil

	case <-timeoutCtx.Done():
		q.mu.Lock()
		q.pending--
		q.mu.Unlock()
		return nil, fmt.Errorf("dolt write queue timeout after %v (%d pending, %d active)", q.timeout, q.pending, q.active)
	}
}

// Stats returns the current queue state for diagnostics.
func (q *DoltWriteQueue) Stats() (pending, active, capacity int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.pending, q.active, cap(q.sem)
}

// Execute runs fn while holding a write slot. This is a convenience wrapper
// around Acquire that handles release automatically.
// If acquiring the slot times out, the function is not executed.
func (q *DoltWriteQueue) Execute(ctx context.Context, fn func() error) error {
	release, err := q.Acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	return fn()
}

// ExecuteWithRetry runs fn while holding a write slot, retrying on Dolt
// optimistic lock errors with exponential backoff. Each retry re-acquires
// the semaphore slot to allow other queued operations to proceed between retries.
func (q *DoltWriteQueue) ExecuteWithRetry(ctx context.Context, maxRetries int, fn func() error) error {
	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		err := q.Execute(ctx, fn)
		if err == nil {
			return nil
		}
		lastErr = err

		// Don't retry non-Dolt errors or timeout errors
		if !isDoltOptimisticLockError(err) {
			return err
		}

		if attempt < maxRetries {
			backoff := doltBackoff(attempt)
			style.PrintWarning("dolt write attempt %d/%d failed (manifest contention), retrying in %v", attempt, maxRetries, backoff)
			time.Sleep(backoff)
		}
	}
	return fmt.Errorf("dolt write failed after %d attempts: %w", maxRetries, lastErr)
}
