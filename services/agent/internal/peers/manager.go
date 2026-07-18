package peers

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"sync"
	"time"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
)

const endpointVerificationCooldown = 5 * time.Second

type Store interface {
	Device(string) (model.Device, error)
	UpsertDevice(model.Device) error
}

type VerifyEndpoint func(context.Context, model.Device, model.Device) (string, error)

// Manager owns the transition from an untrusted discovery candidate to a
// persisted peer endpoint. Discovery transports never update paired endpoints
// directly; a changed address must prove possession of the pinned identity.
type Manager struct {
	store    Store
	verify   VerifyEndpoint
	onRebind func(string)
	now      func() time.Time

	mu       sync.Mutex
	next     map[string]time.Time
	inFlight map[string]bool
}

func New(dataStore Store, verify VerifyEndpoint, onRebind func(string)) *Manager {
	return &Manager{
		store: dataStore, verify: verify, onRebind: onRebind, now: time.Now,
		next: make(map[string]time.Time), inFlight: make(map[string]bool),
	}
}

func (m *Manager) Observe(candidate model.Device, method string) {
	existing, err := m.store.Device(candidate.ID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && existing.Access == "discovered") {
		if err := m.store.UpsertDevice(candidate); err != nil {
			log.Printf("event=device_discovery_store_failed device_id=%s", candidate.ID)
		}
		return
	}
	if err != nil {
		log.Printf("event=device_discovery_store_failed device_id=%s", candidate.ID)
		return
	}
	if existing.Fingerprint != candidate.Fingerprint || (existing.PublicKey != "" && existing.PublicKey != candidate.PublicKey) {
		log.Printf("event=device_discovery_rejected method=%s device_id=%s reason=identity_mismatch", method, candidate.ID)
		return
	}
	if candidate.Address == existing.Address {
		candidate.Access = existing.Access
		candidate.CatalogToken = existing.CatalogToken
		candidate.PrinterIDs = existing.PrinterIDs
		if existing.PublicKey != "" {
			candidate.PublicKey = existing.PublicKey
		}
		if err := m.store.UpsertDevice(candidate); err != nil {
			log.Printf("event=device_discovery_store_failed device_id=%s", candidate.ID)
		}
		return
	}
	if existing.Access == "blocked" || m.verify == nil {
		return
	}
	if existing.PublicKey == "" && (!identity.ValidPublicKey(candidate.PublicKey) || identity.Fingerprint(candidate.PublicKey) != existing.Fingerprint) {
		log.Printf("event=device_endpoint_rebind_rejected device_id=%s reason=public_key_unavailable", candidate.ID)
		return
	}

	now := m.now()
	m.mu.Lock()
	if m.inFlight[candidate.ID] || now.Before(m.next[candidate.ID]) {
		m.mu.Unlock()
		return
	}
	m.inFlight[candidate.ID] = true
	m.next[candidate.ID] = now.Add(endpointVerificationCooldown)
	m.mu.Unlock()

	go m.verifyAndRebind(existing, candidate, method)
}

func (m *Manager) verifyAndRebind(existing, candidate model.Device, method string) {
	defer func() {
		m.mu.Lock()
		delete(m.inFlight, candidate.ID)
		m.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	verificationKey, err := m.verify(ctx, existing, candidate)
	if err != nil {
		log.Printf("event=device_endpoint_rebind_rejected method=%s device_id=%s reason=proof_failed", method, candidate.ID)
		return
	}
	current, err := m.store.Device(existing.ID)
	if err != nil || current.Access != "allowed" || current.Fingerprint != existing.Fingerprint || (current.PublicKey != "" && current.PublicKey != verificationKey) {
		return
	}
	current.PublicKey = verificationKey
	current.OwnerName = candidate.OwnerName
	current.Hostname = candidate.Hostname
	current.IP = candidate.IP
	current.Address = candidate.Address
	current.Status = "online"
	current.LastSeen = m.now().UTC().Format(time.RFC3339)
	if err := m.store.UpsertDevice(current); err != nil {
		log.Printf("event=device_endpoint_rebind_failed device_id=%s reason=store_failed", candidate.ID)
		return
	}
	log.Printf("event=device_endpoint_rebound method=%s device_id=%s address=%s", method, candidate.ID, candidate.Address)
	if m.onRebind != nil {
		m.onRebind(candidate.ID)
	}
}
