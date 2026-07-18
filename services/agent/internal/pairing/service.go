package pairing

import (
	"database/sql"
	"errors"
	"time"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
)

var (
	ErrInvalidRequesterIdentity = errors.New("invalid requester identity")
	ErrPairedIdentityChanged    = errors.New("paired device identity changed; forget the old device before pairing again")
	ErrInvalidCatalogCapability = errors.New("invalid catalog capability")
)

type Store interface {
	Device(string) (model.Device, error)
	ConsumePairingPIN(string, string, time.Time) (string, error)
	UpsertDevice(model.Device) error
	CompleteDevicePairing(string) error
	State(model.SelfDevice) (model.State, error)
	EnsurePrinterGrant(string, string) (string, error)
	EnsureDeviceCatalogToken(string) (string, error)
	AuthorizeDeviceCatalog(string, string) (string, bool, error)
}

type PrinterGrant struct {
	model.Printer
	CapabilityToken string `json:"capabilityToken"`
}

type Result struct {
	NewPIN       string
	Host         model.Device
	Printers     []PrinterGrant
	CatalogToken string
	Bootstrapped bool
	RequesterID  string
}

type Service struct {
	store Store
	self  func() model.SelfDevice
}

func New(dataStore Store, self func() model.SelfDevice) *Service {
	return &Service{store: dataStore, self: self}
}

func (s *Service) Accept(requester model.Device, pin, source, sourceIP string, now time.Time) (Result, error) {
	self := s.self()
	if requester.ID == "" || requester.ID == self.ID || requester.Fingerprint == "" || !identity.ValidPublicKey(requester.PublicKey) || identity.Fingerprint(requester.PublicKey) != requester.Fingerprint {
		return Result{}, ErrInvalidRequesterIdentity
	}
	existing, err := s.store.Device(requester.ID)
	if err == nil {
		if (existing.Access == "allowed" || existing.Access == "blocked") && existing.Fingerprint != requester.Fingerprint {
			return Result{}, ErrPairedIdentityChanged
		}
		requester.IP = existing.IP
		requester.Address = existing.Address
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Result{}, err
	}

	newPIN, err := s.store.ConsumePairingPIN(source, pin, now)
	if err != nil {
		return Result{}, err
	}
	if requester.IP == "" {
		requester.IP = sourceIP
	}
	requester.Status = "online"
	requester.Access = "discovered"
	requester.LastSeen = now.UTC().Format(time.RFC3339)
	if err := s.store.UpsertDevice(requester); err != nil {
		return Result{}, err
	}
	if err := s.store.CompleteDevicePairing(requester.ID); err != nil {
		return Result{}, err
	}
	printers, err := s.SharedPrinters(requester.ID)
	if err != nil {
		return Result{}, err
	}
	catalogToken, err := s.store.EnsureDeviceCatalogToken(requester.ID)
	if err != nil {
		return Result{}, err
	}
	return Result{
		NewPIN: newPIN, Host: hostDevice(self, now), Printers: printers,
		CatalogToken: catalogToken, RequesterID: requester.ID,
	}, nil
}

func (s *Service) Catalog(deviceID, fingerprint, capability string, now time.Time) (Result, error) {
	device, err := s.store.Device(deviceID)
	if err != nil || deviceID == "" || fingerprint == "" || device.Fingerprint != fingerprint {
		return Result{}, ErrInvalidCatalogCapability
	}
	catalogToken, bootstrapped, err := s.store.AuthorizeDeviceCatalog(deviceID, capability)
	if err != nil {
		return Result{}, ErrInvalidCatalogCapability
	}
	printers, err := s.SharedPrinters(deviceID)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Host: hostDevice(s.self(), now), Printers: printers, CatalogToken: catalogToken,
		Bootstrapped: bootstrapped, RequesterID: deviceID,
	}, nil
}

func (s *Service) SharedPrinters(deviceID string) ([]PrinterGrant, error) {
	state, err := s.store.State(s.self())
	if err != nil {
		return nil, err
	}
	printers := make([]PrinterGrant, 0)
	for _, printer := range state.Printers {
		if printer.Source != "local" || !printer.Shared {
			continue
		}
		token, err := s.store.EnsurePrinterGrant(printer.ID, deviceID)
		if err != nil {
			return nil, err
		}
		printer.SystemName = ""
		printers = append(printers, PrinterGrant{Printer: printer, CapabilityToken: token})
	}
	return printers, nil
}

func hostDevice(self model.SelfDevice, now time.Time) model.Device {
	return model.Device{
		ID: self.ID, OwnerName: self.OwnerName, Hostname: self.Hostname,
		Fingerprint: self.Fingerprint, PublicKey: self.PublicKey,
		Status: "online", Access: "allowed", LastSeen: now.UTC().Format(time.RFC3339),
	}
}
