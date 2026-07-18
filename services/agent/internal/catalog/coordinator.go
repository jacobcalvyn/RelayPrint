package catalog

import (
	"context"
	"errors"
	"hash/fnv"
	"log"
	"sync"
	"time"

	"relayprint/services/agent/internal/model"
)

const (
	syncInterval          = 12 * time.Second
	initialFailureBackoff = 30 * time.Second
	maximumFailureBackoff = 2 * time.Minute
	reconnectBackoff      = 15 * time.Minute
)

type ReconnectRequiredError struct {
	Status int
}

func (e *ReconnectRequiredError) Error() string {
	return "printer host no longer accepts this pairing"
}

func NewReconnectRequiredError(status int) error {
	return &ReconnectRequiredError{Status: status}
}

type Snapshot func() (model.State, error)
type Credential func(model.Device, []model.Printer) string
type Sync func(context.Context, model.Device, string) (bool, bool, error)

type syncRequest struct {
	device     model.Device
	credential string
}

type syncRun struct {
	request    syncRequest
	generation uint64
	ctx        context.Context
	cancel     context.CancelFunc
}

// Coordinator owns catalog refresh scheduling independently from HTTP
// handlers. It deliberately does not own persistence or TLS; those operations
// stay behind the injected snapshot and sync boundaries.
type Coordinator struct {
	snapshot   Snapshot
	credential Credential
	syncPeer   Sync
	now        func() time.Time

	mu         sync.Mutex
	next       map[string]time.Time
	generation map[string]uint64
	cancel     map[string]context.CancelFunc
	running    map[string]bool
	pending    map[string]syncRequest
	failures   map[string]failureState
}

type failureState struct {
	count  int
	reason string
}

func New(snapshot Snapshot, credential Credential, syncPeer Sync) *Coordinator {
	return &Coordinator{
		snapshot: snapshot, credential: credential, syncPeer: syncPeer,
		now: time.Now, next: make(map[string]time.Time),
		generation: make(map[string]uint64), cancel: make(map[string]context.CancelFunc),
		running: make(map[string]bool), pending: make(map[string]syncRequest),
		failures: make(map[string]failureState),
	}
}

func (c *Coordinator) Run(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(syncInterval)
		defer ticker.Stop()
		for {
			state, err := c.snapshot()
			if err != nil {
				log.Printf("event=printer_catalog_background_failed reason=state_unavailable")
			} else {
				c.Schedule(state)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (c *Coordinator) Schedule(state model.State) {
	now := c.now()
	for _, device := range state.Devices {
		if device.Access != "allowed" || device.Address == "" || device.Fingerprint == "" {
			continue
		}
		credential := device.CatalogToken
		if credential == "" && c.credential != nil {
			credential = c.credential(device, state.Printers)
		}
		if credential == "" {
			continue
		}
		request := syncRequest{device: device, credential: credential}
		c.mu.Lock()
		if now.Before(c.next[device.ID]) {
			c.mu.Unlock()
			continue
		}
		c.next[device.ID] = now.Add(syncInterval)
		if c.running[device.ID] {
			c.pending[device.ID] = request
			c.mu.Unlock()
			continue
		}
		run := c.beginLocked(request)
		c.mu.Unlock()
		go c.execute(run)
	}
}

func (c *Coordinator) beginLocked(request syncRequest) syncRun {
	deviceID := request.device.ID
	c.generation[deviceID]++
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	c.cancel[deviceID] = cancel
	c.running[deviceID] = true
	return syncRun{request: request, generation: c.generation[deviceID], ctx: ctx, cancel: cancel}
}

func (c *Coordinator) execute(run syncRun) {
	device := run.request.device
	changed, bootstrapped, err := c.syncPeer(run.ctx, device, run.request.credential)
	contextResult := run.ctx.Err()
	run.cancel()
	c.mu.Lock()
	currentGeneration := c.generation[device.ID] == run.generation
	if currentGeneration {
		delete(c.cancel, device.ID)
	}
	c.running[device.ID] = false
	if currentGeneration && (contextResult == nil || errors.Is(contextResult, context.DeadlineExceeded)) {
		if err != nil {
			previous := c.failures[device.ID]
			current := failureState{count: previous.count + 1, reason: err.Error()}
			c.failures[device.ID] = current
			var reconnect *ReconnectRequiredError
			delay := c.failureBackoff(device.ID, current.count)
			if errors.As(err, &reconnect) {
				delay = reconnectBackoff
			}
			c.next[device.ID] = c.now().Add(delay)
			if previous.count == 0 || previous.reason != current.reason {
				log.Printf("event=printer_catalog_sync_failed device_id=%s reason=%q retry_in=%s", device.ID, err.Error(), delay)
			}
		} else {
			if previous := c.failures[device.ID]; previous.count > 0 {
				log.Printf("event=printer_catalog_sync_recovered device_id=%s failures=%d", device.ID, previous.count)
			}
			delete(c.failures, device.ID)
			c.next[device.ID] = c.now().Add(syncInterval)
			if changed || bootstrapped {
				log.Printf("event=printer_catalog_synced device_id=%s changed=%t capability_bootstrapped=%t", device.ID, changed, bootstrapped)
			}
		}
	}
	pending, hasPending := c.pending[device.ID]
	delete(c.pending, device.ID)
	if hasPending && !currentGeneration {
		next := c.beginLocked(pending)
		c.mu.Unlock()
		go c.execute(next)
		return
	}
	c.mu.Unlock()
}

func (c *Coordinator) failureBackoff(deviceID string, count int) time.Duration {
	shift := count - 1
	if shift > 2 {
		shift = 2
	}
	base := initialFailureBackoff * time.Duration(1<<shift)
	if base > maximumFailureBackoff {
		base = maximumFailureBackoff
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(deviceID))
	jitterPercent := time.Duration((hash.Sum32() + uint32(count)) % 21)
	delay := base + (base*jitterPercent)/100
	if delay > maximumFailureBackoff {
		return maximumFailureBackoff
	}
	return delay
}

func (c *Coordinator) Invalidate(deviceID string) {
	c.mu.Lock()
	if cancel := c.cancel[deviceID]; cancel != nil {
		cancel()
		delete(c.cancel, deviceID)
	}
	c.generation[deviceID]++
	delete(c.next, deviceID)
	delete(c.failures, deviceID)
	c.mu.Unlock()
}

func (c *Coordinator) InvalidateAll() {
	c.mu.Lock()
	deviceIDs := make(map[string]struct{})
	for deviceID := range c.generation {
		deviceIDs[deviceID] = struct{}{}
	}
	for deviceID := range c.next {
		deviceIDs[deviceID] = struct{}{}
	}
	for deviceID := range c.failures {
		deviceIDs[deviceID] = struct{}{}
	}
	for deviceID, cancel := range c.cancel {
		cancel()
		deviceIDs[deviceID] = struct{}{}
	}
	for deviceID := range deviceIDs {
		c.generation[deviceID]++
		delete(c.cancel, deviceID)
		delete(c.next, deviceID)
		delete(c.failures, deviceID)
		delete(c.pending, deviceID)
	}
	c.mu.Unlock()
}
