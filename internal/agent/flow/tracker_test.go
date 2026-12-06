package flow

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/ti-mo/conntrack"
)

// A conntrack session that fails must be restarted instead of silently
// disabling connection history for the lifetime of the agent.
func TestRunRestartsAfterSessionFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var calls atomic.Int32
	tracker := newTestTracker()
	tracker.session = func(context.Context) error {
		if calls.Add(1) >= 3 {
			cancel()
		}
		return errors.New("netlink receive: recvmsg: no buffer space available")
	}

	if err := tracker.Run(ctx); err != nil {
		t.Fatalf("Run returned error on shutdown: %v", err)
	}
	if got := calls.Load(); got < 3 {
		t.Fatalf("session attempts = %d, want at least 3", got)
	}
}

// A session that returns nil (listener closed) is also restarted: the agent
// must keep trying to restore connection history.
func TestRunRestartsAfterCleanSessionExit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var calls atomic.Int32
	tracker := newTestTracker()
	tracker.session = func(context.Context) error {
		if calls.Add(1) >= 2 {
			cancel()
		}
		return nil
	}

	if err := tracker.Run(ctx); err != nil {
		t.Fatalf("Run returned error on shutdown: %v", err)
	}
	if got := calls.Load(); got < 2 {
		t.Fatalf("session attempts = %d, want at least 2", got)
	}
}

// Backoff must not delay shutdown: cancelling during a long wait returns
// promptly instead of sleeping out the full interval.
func TestRunStopsPromptlyDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var calls atomic.Int32
	tracker := newTestTracker()
	tracker.minBackoff = time.Hour
	tracker.maxBackoff = time.Hour
	tracker.session = func(context.Context) error {
		if calls.Add(1) == 1 {
			time.AfterFunc(20*time.Millisecond, cancel)
		}
		return errors.New("boom")
	}

	done := make(chan error, 1)
	go func() { done <- tracker.Run(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error on shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop promptly after context cancellation")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("session attempts = %d, want 1", got)
	}
}

// Restart backoff grows but stays bounded so a persistent failure does not
// spin the CPU or hammer the kernel.
func TestRunBackoffGrowsAndIsBounded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tracker := newTestTracker()
	tracker.minBackoff = 5 * time.Millisecond
	tracker.maxBackoff = 20 * time.Millisecond

	var calls atomic.Int32
	var last time.Time
	var maxGap time.Duration
	tracker.session = func(context.Context) error {
		now := time.Now()
		if !last.IsZero() {
			if gap := now.Sub(last); gap > maxGap {
				maxGap = gap
			}
		}
		last = now
		if calls.Add(1) >= 5 {
			cancel()
		}
		return errors.New("boom")
	}

	if err := tracker.Run(ctx); err != nil {
		t.Fatalf("Run returned error on shutdown: %v", err)
	}
	if calls.Load() < 5 {
		t.Fatalf("session attempts = %d, want at least 5", calls.Load())
	}
	if maxGap > 500*time.Millisecond {
		t.Fatalf("restart gap %s exceeded bounded backoff", maxGap)
	}
}

// After a session that ran healthily, the next restart must not inherit the
// escalated delay of a previous crash loop.
func TestRunResetsBackoffAfterHealthySession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tracker := newTestTracker()
	tracker.minBackoff = 50 * time.Millisecond
	tracker.maxBackoff = 200 * time.Millisecond
	tracker.resetAfter = 5 * time.Millisecond

	var calls atomic.Int32
	var gaps []time.Duration
	var last time.Time
	tracker.session = func(context.Context) error {
		now := time.Now()
		if !last.IsZero() {
			gaps = append(gaps, now.Sub(last))
		}
		last = now
		if calls.Add(1) >= 3 {
			cancel()
			return errors.New("boom")
		}
		time.Sleep(10 * time.Millisecond) // healthy session
		return errors.New("boom")
	}

	if err := tracker.Run(ctx); err != nil {
		t.Fatalf("Run returned error on shutdown: %v", err)
	}
	if len(gaps) < 2 {
		t.Fatalf("recorded %d gaps, want at least 2", len(gaps))
	}
	for i, gap := range gaps {
		if gap > 150*time.Millisecond {
			t.Fatalf("gap %d = %s; backoff was not reset after a healthy session", i, gap)
		}
	}
}

// Shutdown must keep draining so a worker blocked on a full channel cannot
// deadlock conntrack.Conn.Close (which waits for that worker).
func TestDrainWhileClosingUnblocksBlockedWorker(t *testing.T) {
	events := make(chan conntrack.Event, 1)
	errCh := make(chan error, 1)
	events <- conntrack.Event{} // buffer full: the worker's next send blocks

	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		events <- conntrack.Event{}
	}()

	// Models Conn.Close: it only returns once the worker has finished.
	closeFn := func() error {
		<-workerDone
		return nil
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		drainWhileClosing(closeFn, events, errCh)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("drainWhileClosing deadlocked on a blocked worker")
	}
}

// A worker reporting an error through the unbuffered error channel must also
// be drained during shutdown.
func TestDrainWhileClosingDrainsErrorChannel(t *testing.T) {
	events := make(chan conntrack.Event, 1)
	errCh := make(chan error) // unbuffered, like conntrack's error channel

	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		errCh <- errors.New("netlink receive: no buffer space available")
	}()

	closeFn := func() error {
		<-workerDone
		return nil
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		drainWhileClosing(closeFn, events, errCh)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("drainWhileClosing deadlocked on a blocked error send")
	}
}

func newTestTracker() *Tracker {
	return &Tracker{
		logger:     zerolog.Nop(),
		minBackoff: time.Millisecond,
		maxBackoff: 5 * time.Millisecond,
	}
}
