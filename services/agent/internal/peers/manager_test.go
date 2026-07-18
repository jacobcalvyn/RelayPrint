package peers

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
)

type memoryStore struct {
	mu      sync.Mutex
	devices map[string]model.Device
}

func (s *memoryStore) Device(id string) (model.Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	device, ok := s.devices[id]
	if !ok {
		return model.Device{}, sql.ErrNoRows
	}
	return device, nil
}

func (s *memoryStore) UpsertDevice(device model.Device) error {
	s.mu.Lock()
	s.devices[device.ID] = device
	s.mu.Unlock()
	return nil
}

func TestObserveDeduplicatesDiscoveryMethods(t *testing.T) {
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	store := &memoryStore{devices: map[string]model.Device{}}
	manager := New(store, nil, nil)
	candidate := model.Device{ID: "peer", Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey, Address: "https://192.168.1.2:53843", Access: "discovered"}
	manager.Observe(candidate, "mdns")
	manager.Observe(candidate, "udp-multicast")
	if len(store.devices) != 1 {
		t.Fatalf("duplicate discovery created multiple peers: %#v", store.devices)
	}
}

func TestObserveRebindsOnlyAfterIdentityProof(t *testing.T) {
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := identity.Fingerprint(publicKey)
	store := &memoryStore{devices: map[string]model.Device{
		"peer": {ID: "peer", Fingerprint: fingerprint, PublicKey: publicKey, Address: "https://192.168.1.2:53843", Access: "allowed"},
	}}
	rebound := make(chan string, 1)
	manager := New(store, func(context.Context, model.Device, model.Device) (string, error) { return publicKey, nil }, func(id string) { rebound <- id })
	manager.Observe(model.Device{ID: "peer", Fingerprint: fingerprint, PublicKey: publicKey, Address: "https://192.168.1.9:53843", IP: "192.168.1.9", Access: "discovered"}, "mdns")
	select {
	case <-rebound:
	case <-time.After(time.Second):
		t.Fatal("verified endpoint was not rebound")
	}
	stored, err := store.Device("peer")
	if err != nil || stored.Address != "https://192.168.1.9:53843" {
		t.Fatalf("unexpected rebound peer: %#v %v", stored, err)
	}
}

func TestObserveRejectsIdentityMismatchBeforeVerification(t *testing.T) {
	firstKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	secondKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	store := &memoryStore{devices: map[string]model.Device{
		"peer": {ID: "peer", Fingerprint: identity.Fingerprint(firstKey), PublicKey: firstKey, Address: "https://192.168.1.2:53843", Access: "allowed"},
	}}
	verified := make(chan struct{}, 1)
	manager := New(store, func(context.Context, model.Device, model.Device) (string, error) {
		verified <- struct{}{}
		return secondKey, nil
	}, nil)
	manager.Observe(model.Device{ID: "peer", Fingerprint: identity.Fingerprint(secondKey), PublicKey: secondKey, Address: "https://192.168.1.9:53843"}, "udp-multicast")
	select {
	case <-verified:
		t.Fatal("identity mismatch reached endpoint verifier")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestObserveKeepsPinnedEndpointWhenProofFails(t *testing.T) {
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := identity.Fingerprint(publicKey)
	original := model.Device{ID: "peer", Fingerprint: fingerprint, PublicKey: publicKey, Address: "https://192.168.1.2:53843", Access: "allowed"}
	store := &memoryStore{devices: map[string]model.Device{"peer": original}}
	verified := make(chan struct{}, 1)
	manager := New(store, func(context.Context, model.Device, model.Device) (string, error) {
		verified <- struct{}{}
		return "", errors.New("invalid proof")
	}, nil)
	manager.Observe(model.Device{ID: "peer", Fingerprint: fingerprint, PublicKey: publicKey, Address: "https://192.168.1.9:53843", Access: "discovered"}, "mdns")
	select {
	case <-verified:
	case <-time.After(time.Second):
		t.Fatal("endpoint proof was not attempted")
	}
	time.Sleep(20 * time.Millisecond)
	stored, err := store.Device("peer")
	if err != nil || stored.Address != original.Address {
		t.Fatalf("failed proof changed the pinned endpoint: %+v %v", stored, err)
	}
}
