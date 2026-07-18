package catalog

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"relayprint/services/agent/internal/model"
)

func waitForIdle(t *testing.T, coordinator *Coordinator, deviceID string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		coordinator.mu.Lock()
		running := coordinator.running[deviceID]
		coordinator.mu.Unlock()
		if !running {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("catalog coordinator did not become idle for %s", deviceID)
}

func TestScheduleIsRateLimitedUntilInvalidated(t *testing.T) {
	var calls atomic.Int32
	done := make(chan struct{}, 2)
	coordinator := New(func() (model.State, error) { return model.State{}, nil }, nil, func(context.Context, model.Device, string) (bool, bool, error) {
		calls.Add(1)
		done <- struct{}{}
		return false, false, nil
	})
	state := model.State{Devices: []model.Device{{ID: "peer", Access: "allowed", Address: "https://192.168.1.2:53843", Fingerprint: "fingerprint", CatalogToken: "token"}}}
	coordinator.Schedule(state)
	coordinator.Schedule(state)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("catalog sync was not scheduled")
	}
	time.Sleep(20 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatalf("catalog sync was duplicated: %d", calls.Load())
	}
	coordinator.Invalidate("peer")
	coordinator.Schedule(state)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("invalidated catalog was not scheduled")
	}
}

func TestFailedSyncUsesBackoffAndInvalidateResetsIt(t *testing.T) {
	var calls atomic.Int32
	done := make(chan struct{}, 3)
	coordinator := New(func() (model.State, error) { return model.State{}, nil }, nil, func(context.Context, model.Device, string) (bool, bool, error) {
		calls.Add(1)
		done <- struct{}{}
		return false, false, errors.New("host unavailable")
	})
	now := time.Date(2026, 7, 18, 0, 0, 0, 0, time.UTC)
	coordinator.now = func() time.Time { return now }
	state := model.State{Devices: []model.Device{{ID: "offline-peer", Access: "allowed", Address: "https://192.168.1.2:53843", Fingerprint: "fingerprint", CatalogToken: "token"}}}
	coordinator.Schedule(state)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("initial failed sync did not run")
	}
	waitForIdle(t, coordinator, "offline-peer")
	now = now.Add(20 * time.Second)
	coordinator.Schedule(state)
	time.Sleep(30 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatalf("failure backoff did not suppress a retry: %d", calls.Load())
	}
	coordinator.Invalidate("offline-peer")
	coordinator.Schedule(state)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("invalidation did not reset failure backoff")
	}
}

func TestReconnectFailureUsesLongBackoff(t *testing.T) {
	done := make(chan struct{}, 1)
	coordinator := New(func() (model.State, error) { return model.State{}, nil }, nil, func(context.Context, model.Device, string) (bool, bool, error) {
		done <- struct{}{}
		return false, false, NewReconnectRequiredError(403)
	})
	now := time.Date(2026, 7, 18, 0, 0, 0, 0, time.UTC)
	coordinator.now = func() time.Time { return now }
	state := model.State{Devices: []model.Device{{ID: "forgotten-peer", Access: "allowed", Address: "https://192.168.1.2:53843", Fingerprint: "fingerprint", CatalogToken: "token"}}}
	coordinator.Schedule(state)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reconnect failure did not run")
	}
	time.Sleep(20 * time.Millisecond)
	coordinator.mu.Lock()
	next := coordinator.next["forgotten-peer"]
	coordinator.mu.Unlock()
	if next.Before(now.Add(10 * time.Minute)) {
		t.Fatalf("reconnect failure remained on an aggressive polling interval: %s", next.Sub(now))
	}
}

func TestInvalidateAllClearsEveryPeerBackoff(t *testing.T) {
	coordinator := New(func() (model.State, error) { return model.State{}, nil }, nil, func(context.Context, model.Device, string) (bool, bool, error) {
		return false, false, nil
	})
	coordinator.next["one"] = time.Now().Add(time.Hour)
	coordinator.next["two"] = time.Now().Add(time.Hour)
	coordinator.failures["one"] = failureState{count: 3, reason: "offline"}
	coordinator.InvalidateAll()
	if len(coordinator.next) != 0 || len(coordinator.failures) != 0 || coordinator.generation["one"] == 0 || coordinator.generation["two"] == 0 {
		t.Fatalf("global invalidation did not reset coordinator state: next=%v failures=%v generations=%v", coordinator.next, coordinator.failures, coordinator.generation)
	}
}

func TestInvalidateCancelsStaleSyncBeforeSchedulingReplacement(t *testing.T) {
	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	replacement := make(chan model.Device, 1)
	var calls atomic.Int32
	coordinator := New(func() (model.State, error) { return model.State{}, nil }, nil, func(ctx context.Context, device model.Device, _ string) (bool, bool, error) {
		if calls.Add(1) == 1 {
			started <- struct{}{}
			<-ctx.Done()
			cancelled <- struct{}{}
			return false, false, ctx.Err()
		}
		replacement <- device
		return true, false, nil
	})
	stale := model.State{Devices: []model.Device{{ID: "peer", Access: "allowed", Address: "https://192.168.1.2:53843", Fingerprint: "fingerprint", CatalogToken: "token"}}}
	coordinator.Schedule(stale)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("stale catalog sync did not start")
	}

	coordinator.Invalidate("peer")
	fresh := stale
	fresh.Devices[0].Address = "https://192.168.1.9:53843"
	coordinator.Schedule(fresh)
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("stale catalog sync was not cancelled")
	}
	select {
	case device := <-replacement:
		if device.Address != fresh.Devices[0].Address {
			t.Fatalf("replacement used stale endpoint: %+v", device)
		}
	case <-time.After(time.Second):
		t.Fatal("replacement catalog sync was not scheduled")
	}
}
