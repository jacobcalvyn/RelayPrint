package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OpenPrinting/goipp"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/ippserver"
	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/platform"
	"relayprint/services/agent/internal/printqueue"
	"relayprint/services/agent/internal/securetransport"
	"relayprint/services/agent/internal/store"
)

type Server struct {
	store         *store.Store
	system        platform.System
	self          model.SelfDevice
	refresh       func() error
	devToken      bool
	ipp           *ippserver.Server
	queue         *printqueue.Manager
	remote        *http.Client
	network       NetworkMonitor
	ippProxyPort  int
	selfMu        sync.RWMutex
	discoveryMu   sync.RWMutex
	discoveryScan func()
	catalogMu     sync.Mutex
	catalogNext   map[string]time.Time
	rebindMu      sync.Mutex
	rebindNext    map[string]time.Time
	spoolDir      string
}

const (
	publicProtocolVersion = 3
	DefaultIPPProxyPort   = 53845
	maxIPPProxyResponse   = 4 * 1024 * 1024
)

type NetworkMonitor interface {
	Snapshot() model.NetworkStatus
	Check(context.Context)
	MarkInbound()
	OpenSettings() error
}

func New(dataStore *store.Store, system platform.System, self model.SelfDevice, refresh func() error, spoolDir string, devToken bool, network NetworkMonitor, ippProxyPort int) (*Server, error) {
	if ippProxyPort < 1 || ippProxyPort > 65535 {
		return nil, errors.New("invalid local IPP proxy port")
	}
	ipp, err := ippserver.New(dataStore, system, self, spoolDir)
	if err != nil {
		return nil, err
	}
	return &Server{
		store: dataStore, system: system, self: self, refresh: refresh, devToken: devToken,
		ipp: ipp, queue: printqueue.New(dataStore, system, spoolDir), network: network, ippProxyPort: ippProxyPort, spoolDir: spoolDir,
		catalogNext: make(map[string]time.Time), rebindNext: make(map[string]time.Time),
	}, nil
}

func (s *Server) LocalHandler(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /v1/state", s.state)
	mux.HandleFunc("POST /v1/printers/refresh", s.refreshPrinters)
	mux.HandleFunc("POST /v1/printers/{id}/share", s.sharePrinter)
	mux.HandleFunc("POST /v1/printers/{id}/install", s.installPrinter)
	mux.HandleFunc("POST /v1/printers/{id}/remove", s.removePrinter)
	mux.HandleFunc("POST /v1/printers/{id}/grant", s.printerGrant)
	mux.HandleFunc("POST /v1/system/printers/open-settings", s.openPrinterSettings)
	mux.HandleFunc("POST /v1/system/network/open-settings", s.openNetworkSettings)
	mux.HandleFunc("POST /v1/network/check", s.checkNetwork)
	mux.HandleFunc("POST /v1/network/discover", s.discoverNetwork)
	mux.HandleFunc("POST /v1/devices/probe", s.probeDevice)
	mux.HandleFunc("POST /v1/devices/{id}/access", s.deviceAccess)
	mux.HandleFunc("POST /v1/devices/{id}/pair", s.pairDevice)
	mux.HandleFunc("POST /v1/devices/{id}/forget", s.forgetDevice)
	mux.HandleFunc("POST /v1/jobs", s.createJob)
	mux.HandleFunc("POST /v1/printers/{printerID}/jobs/{jobID}/cancel", s.cancelPrinterJob)
	mux.HandleFunc("POST /v1/jobs/{id}/cancel", s.cancelJob)
	mux.HandleFunc("POST /v1/settings/owner", s.updateOwner)
	mux.HandleFunc("POST /v1/pairing/rotate", s.rotatePIN)
	return s.accessLog("local", s.cors(s.authorize(token, mux)))
}

func (s *Server) SetDiscoveryScan(scan func()) {
	s.discoveryMu.Lock()
	s.discoveryScan = scan
	s.discoveryMu.Unlock()
}

// RunBackground keeps remote printer catalogs fresh even when no desktop
// renderer is open. Calls are rate-limited by scheduleCatalogSync.
func (s *Server) RunBackground(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(catalogSyncInterval)
		defer ticker.Stop()
		for {
			state, err := s.store.State(s.selfSnapshot())
			if err != nil {
				log.Printf("event=printer_catalog_background_failed reason=state_unavailable")
			} else {
				s.scheduleCatalogSync(state)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// ObserveDiscoveredDevice keeps paired endpoints pinned until the candidate
// proves possession of the same Ed25519 identity key.
func (s *Server) ObserveDiscoveredDevice(device model.Device, method string) {
	existing, err := s.store.Device(device.ID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && existing.Access == "discovered") {
		if err := s.store.UpsertDevice(device); err != nil {
			log.Printf("event=device_discovery_store_failed device_id=%s", device.ID)
		}
		return
	}
	if err != nil {
		log.Printf("event=device_discovery_store_failed device_id=%s", device.ID)
		return
	}
	if existing.Fingerprint != device.Fingerprint || (existing.PublicKey != "" && existing.PublicKey != device.PublicKey) {
		log.Printf("event=device_discovery_rejected method=%s device_id=%s reason=identity_mismatch", method, device.ID)
		return
	}
	if device.Address == existing.Address {
		device.Access = existing.Access
		device.CatalogToken = existing.CatalogToken
		device.PrinterIDs = existing.PrinterIDs
		if existing.PublicKey != "" {
			device.PublicKey = existing.PublicKey
		}
		if err := s.store.UpsertDevice(device); err != nil {
			log.Printf("event=device_discovery_store_failed device_id=%s", device.ID)
		}
		return
	}
	if existing.Access == "blocked" {
		return
	}
	if existing.PublicKey == "" && (!identity.ValidPublicKey(device.PublicKey) || identity.Fingerprint(device.PublicKey) != existing.Fingerprint) {
		log.Printf("event=device_endpoint_rebind_rejected device_id=%s reason=public_key_unavailable", device.ID)
		return
	}
	now := time.Now()
	s.rebindMu.Lock()
	if now.Before(s.rebindNext[device.ID]) {
		s.rebindMu.Unlock()
		return
	}
	s.rebindNext[device.ID] = now.Add(5 * time.Second)
	s.rebindMu.Unlock()
	go s.verifyDeviceEndpoint(existing, device, method)
}

func (s *Server) PublicHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /v1/public/info", func(w http.ResponseWriter, _ *http.Request) {
		self := s.selfSnapshot()
		state, err := s.store.State(self)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
		shared := make([]model.Printer, 0)
		for _, printer := range state.Printers {
			if printer.Source == "local" && printer.Shared {
				printer.SystemName = ""
				shared = append(shared, printer)
			}
		}
		s.writeJSON(w, http.StatusOK, map[string]any{
			"device": map[string]string{
				"id": self.ID, "ownerName": self.OwnerName, "hostname": self.Hostname, "fingerprint": self.Fingerprint, "publicKey": self.PublicKey,
			},
			"printers":        shared,
			"protocolVersion": publicProtocolVersion,
			"requiresPairing": true,
		})
	})
	mux.HandleFunc("POST /v1/public/pair", s.acceptPairing)
	mux.HandleFunc("POST /v1/public/identity-proof", s.identityProof)
	mux.HandleFunc("POST /v1/public/catalog", s.publicCatalog)
	mux.HandleFunc("GET /v1/public/printers/{printerID}/queue", s.publicQueue)
	mux.HandleFunc("POST /v1/public/printers/{printerID}/jobs/{jobID}/cancel", s.publicCancelJob)
	mux.Handle("POST /ipp/{printerID}/{token}", s.ipp)
	return s.accessLog("lan", mux)
}

// LocalIPPHandler is the stable loopback endpoint installed in the operating
// system. It keeps capability tokens out of queue URLs and forwards IPP over a
// public-key-pinned TLS connection to the selected host.
func (s *Server) LocalIPPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /ipp-bridge/{deviceID}/{printerID}", s.proxyIPP)
	return s.accessLog("ipp-loopback", mux)
}

func (s *Server) proxyIPP(w http.ResponseWriter, r *http.Request) {
	printer, err := s.store.Printer(r.PathValue("printerID"))
	if err != nil || printer.Source != "remote" || printer.HostDeviceID != r.PathValue("deviceID") || printer.RemoteToken == "" {
		http.Error(w, "remote printer is unavailable", http.StatusNotFound)
		return
	}
	device, err := s.store.Device(printer.HostDeviceID)
	if err != nil || device.Access != "allowed" || device.PublicKey == "" || device.Fingerprint == "" {
		http.Error(w, "printer host is not paired", http.StatusForbidden)
		return
	}
	endpoint, err := remoteHostEndpoint(device.Address, "/ipp/"+url.PathEscape(printer.ID)+"/"+url.PathEscape(printer.RemoteToken))
	if err != nil {
		http.Error(w, "invalid printer host", http.StatusBadGateway)
		return
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, endpoint, io.LimitReader(r.Body, 101*1024*1024))
	if err != nil {
		http.Error(w, "invalid printer host", http.StatusBadGateway)
		return
	}
	request.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	request.Header.Set("Accept", "application/ipp")
	response, err := s.clientFor(device, 2*time.Minute).Do(request)
	if err != nil {
		log.Printf("event=ipp_proxy_failed printer_id=%s host_device_id=%s reason=host_unreachable", printer.ID, printer.HostDeviceID)
		http.Error(w, "printer host is unavailable", http.StatusServiceUnavailable)
		return
	}
	defer response.Body.Close()
	contentType := response.Header.Get("Content-Type")
	body, err := readBoundedResponse(response.Body, maxIPPProxyResponse)
	if err != nil {
		log.Printf("event=ipp_proxy_response_failed printer_id=%s host_device_id=%s reason=invalid_size", printer.ID, printer.HostDeviceID)
		http.Error(w, "printer host returned an invalid response", http.StatusBadGateway)
		return
	}
	if strings.EqualFold(strings.TrimSpace(strings.Split(contentType, ";")[0]), goipp.ContentType) {
		body, err = sanitizeIPPProxyResponse(body, endpoint, printer.IPPURI, printer.RemoteToken)
		if err != nil {
			log.Printf("event=ipp_proxy_response_failed printer_id=%s host_device_id=%s reason=invalid_ipp", printer.ID, printer.HostDeviceID)
			http.Error(w, "printer host returned an invalid IPP response", http.StatusBadGateway)
			return
		}
	}
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(response.StatusCode)
	if _, err := w.Write(body); err != nil {
		log.Printf("event=ipp_proxy_response_failed printer_id=%s host_device_id=%s", printer.ID, printer.HostDeviceID)
	}
}

func readBoundedResponse(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("response exceeds limit")
	}
	return data, nil
}

func sanitizeIPPProxyResponse(data []byte, upstreamURI, localURI, secret string) ([]byte, error) {
	if upstreamURI == "" || localURI == "" || secret == "" {
		return nil, errors.New("IPP proxy URI translation is incomplete")
	}
	message := &goipp.Message{}
	if err := message.Decode(bytes.NewReader(data)); err != nil {
		return nil, err
	}
	if message.Groups != nil {
		for index := range message.Groups {
			rewriteIPPAttributes(message.Groups[index].Attrs, upstreamURI, localURI)
		}
	} else {
		groups := []*goipp.Attributes{
			&message.Operation, &message.Job, &message.Printer, &message.Unsupported,
			&message.Subscription, &message.EventNotification, &message.Resource,
			&message.Document, &message.System, &message.Future11, &message.Future12,
			&message.Future13, &message.Future14, &message.Future15,
		}
		for _, attributes := range groups {
			rewriteIPPAttributes(*attributes, upstreamURI, localURI)
		}
	}
	var output bytes.Buffer
	if err := message.Encode(&output); err != nil {
		return nil, err
	}
	if bytes.Contains(output.Bytes(), []byte(secret)) {
		return nil, errors.New("IPP response still contains a printer capability")
	}
	return output.Bytes(), nil
}

func rewriteIPPAttributes(attributes goipp.Attributes, upstreamURI, localURI string) {
	for attributeIndex := range attributes {
		for valueIndex := range attributes[attributeIndex].Values {
			value := &attributes[attributeIndex].Values[valueIndex]
			if value.T == goipp.TagURI {
				if uri, ok := value.V.(goipp.String); ok {
					text := string(uri)
					if text == upstreamURI || strings.HasPrefix(text, upstreamURI+"/") {
						value.V = goipp.String(localURI + strings.TrimPrefix(text, upstreamURI))
					}
				}
			}
			if collection, ok := value.V.(goipp.Collection); ok {
				rewriteIPPAttributes(goipp.Attributes(collection), upstreamURI, localURI)
				value.V = collection
			}
		}
	}
}

func (s *Server) authorize(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}
		provided := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if provided == "" || provided != token {
			s.writeError(w, http.StatusUnauthorized, errors.New("invalid local control token"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if s.devToken && (strings.HasPrefix(origin, "http://127.0.0.1:") || strings.HasPrefix(origin, "http://localhost:")) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Headers", "authorization, content-type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]any{"status": "ready", "version": 1, "time": time.Now().UTC().Format(time.RFC3339)})
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	state, err := s.store.State(s.selfSnapshot())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	if r != nil && r.Method == http.MethodGet && r.URL.Path == "/v1/state" {
		s.scheduleCatalogSync(state)
		s.mergeRemoteQueues(r.Context(), &state)
	}
	if s.network != nil {
		state.Network = s.network.Snapshot()
	}
	s.writeJSON(w, http.StatusOK, state)
}

func (s *Server) checkNetwork(w http.ResponseWriter, r *http.Request) {
	if s.network == nil {
		s.writeError(w, http.StatusNotImplemented, errors.New("network diagnostics are unavailable"))
		return
	}
	s.network.Check(r.Context())
	s.state(w, nil)
}

func (s *Server) discoverNetwork(w http.ResponseWriter, _ *http.Request) {
	s.discoveryMu.RLock()
	scan := s.discoveryScan
	s.discoveryMu.RUnlock()
	if scan == nil {
		s.writeError(w, http.StatusServiceUnavailable, errors.New("LAN discovery is not running"))
		return
	}
	scan()
	log.Printf("event=discovery_scan_requested source=desktop")
	s.state(w, nil)
}

func (s *Server) openNetworkSettings(w http.ResponseWriter, _ *http.Request) {
	if s.network == nil {
		s.writeError(w, http.StatusNotImplemented, errors.New("network settings are unavailable"))
		return
	}
	if err := s.network.OpenSettings(); err != nil {
		s.writeError(w, http.StatusBadGateway, err)
		return
	}
	log.Printf("event=network_settings_opened")
	s.state(w, nil)
}

func (s *Server) refreshPrinters(w http.ResponseWriter, _ *http.Request) {
	if err := s.refresh(); err != nil {
		s.writeError(w, http.StatusBadGateway, err)
		return
	}
	s.state(w, nil)
}

func (s *Server) sharePrinter(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Shared bool `json:"shared"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.SetPrinterShared(r.PathValue("id"), body.Shared); err != nil {
		s.writeError(w, http.StatusNotFound, err)
		return
	}
	log.Printf("event=printer_share printer_id=%s shared=%t", r.PathValue("id"), body.Shared)
	s.state(w, nil)
}

func (s *Server) installPrinter(w http.ResponseWriter, r *http.Request) {
	printer, err := s.store.Printer(r.PathValue("id"))
	if err != nil {
		s.writeError(w, http.StatusNotFound, errors.New("printer not found"))
		return
	}
	if printer.Source != "remote" {
		s.writeError(w, http.StatusBadRequest, errors.New("local printers are already installed by the operating system"))
		return
	}
	if printer.IPPURI == "" {
		s.writeError(w, http.StatusConflict, errors.New("pair with the printer host before installing this printer"))
		return
	}
	if printer.SystemName == "" {
		systemName, err := s.system.InstallRemote(printer.DisplayName, printer.IPPURI)
		if err != nil {
			s.writeError(w, http.StatusBadGateway, err)
			return
		}
		if err := s.store.SetPrinterSystemName(printer.ID, systemName); err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
		log.Printf("event=printer_installed printer_id=%s system_name=%s", printer.ID, systemName)
	}
	s.state(w, r)
}

func (s *Server) removePrinter(w http.ResponseWriter, r *http.Request) {
	printer, err := s.store.Printer(r.PathValue("id"))
	if err != nil {
		s.writeError(w, http.StatusNotFound, errors.New("printer not found"))
		return
	}
	if printer.Source != "remote" {
		s.writeError(w, http.StatusBadRequest, errors.New("RelayPrint cannot remove a local operating-system printer"))
		return
	}
	if printer.SystemName != "" {
		if err := s.system.RemoveRemote(printer.SystemName); err != nil {
			s.writeError(w, http.StatusBadGateway, err)
			return
		}
		if err := s.store.SetPrinterSystemName(printer.ID, ""); err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
		log.Printf("event=printer_removed printer_id=%s", printer.ID)
	}
	s.state(w, r)
}

func (s *Server) openPrinterSettings(w http.ResponseWriter, r *http.Request) {
	if err := s.system.OpenPrinterSettings(); err != nil {
		s.writeError(w, http.StatusBadGateway, err)
		return
	}
	log.Printf("event=printer_settings_opened")
	s.state(w, r)
}

func (s *Server) printerGrant(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceID string `json:"deviceId"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	if body.DeviceID == "" {
		body.DeviceID = s.self.ID
	}
	token, err := s.store.EnsurePrinterGrant(r.PathValue("id"), body.DeviceID)
	if err != nil {
		s.writeError(w, http.StatusForbidden, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"token": token, "deviceId": body.DeviceID})
}

func (s *Server) publicQueue(w http.ResponseWriter, r *http.Request) {
	printer, deviceID, err := s.authorizePrinterGrant(r)
	if err != nil {
		s.writeError(w, http.StatusForbidden, errors.New("invalid or revoked printer grant"))
		return
	}
	jobs, err := s.store.JobsForDevice(printer.ID, deviceID)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

func (s *Server) publicCancelJob(w http.ResponseWriter, r *http.Request) {
	printer, deviceID, err := s.authorizePrinterGrant(r)
	if err != nil {
		s.writeError(w, http.StatusForbidden, errors.New("invalid or revoked printer grant"))
		return
	}
	job, err := s.store.Job(r.PathValue("jobID"))
	if err != nil || job.PrinterID != printer.ID || job.OwnerDeviceID != deviceID {
		s.writeAPIError(w, http.StatusNotFound, "job_not_found", "Print job was not found for this printer")
		return
	}
	if err := s.queue.Cancel(job.ID, deviceID, false); err != nil {
		s.writeCancelError(w, err)
		return
	}
	log.Printf("event=job_cancelled job_id=%s printer_id=%s device_id=%s channel=lan", job.ID, printer.ID, deviceID)
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

func (s *Server) authorizePrinterGrant(r *http.Request) (model.Printer, string, error) {
	printerID := r.PathValue("printerID")
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == "" {
		return model.Printer{}, "", errors.New("missing printer grant")
	}
	deviceID, err := s.store.ValidatePrinterGrant(printerID, token)
	if err != nil {
		return model.Printer{}, "", err
	}
	printer, err := s.store.Printer(printerID)
	if err != nil || printer.Source != "local" || !printer.Shared {
		return model.Printer{}, "", errors.New("shared printer not found")
	}
	return printer, deviceID, nil
}

func (s *Server) mergeRemoteQueues(ctx context.Context, state *model.State) {
	type queueResult struct {
		jobs []model.Job
	}
	results := make(chan queueResult, len(state.Printers))
	var wait sync.WaitGroup
	for _, printer := range state.Printers {
		if printer.Source != "remote" || printer.IPPURI == "" {
			continue
		}
		printer := printer
		wait.Add(1)
		go func() {
			defer wait.Done()
			endpoint, token, err := remotePrinterEndpoint(printer, "/queue")
			if err != nil {
				return
			}
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return
			}
			request.Header.Set("Authorization", "Bearer "+token)
			device, err := s.store.Device(printer.HostDeviceID)
			if err != nil {
				return
			}
			response, err := s.clientFor(device, 3*time.Second).Do(request)
			if err != nil {
				return
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				return
			}
			var payload struct {
				Jobs []model.Job `json:"jobs"`
			}
			if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&payload); err == nil {
				results <- queueResult{jobs: payload.Jobs}
			}
		}()
	}
	go func() {
		wait.Wait()
		close(results)
	}()
	seen := make(map[string]bool, len(state.Jobs))
	for _, job := range state.Jobs {
		seen[job.ID] = true
	}
	for result := range results {
		for _, job := range result.jobs {
			if !seen[job.ID] {
				seen[job.ID] = true
				state.Jobs = append(state.Jobs, job)
			}
		}
	}
}

func remotePrinterEndpoint(printer model.Printer, suffix string) (string, string, error) {
	if printer.RemoteToken == "" || len(printer.RemoteToken) > 512 {
		return "", "", errors.New("invalid remote printer capability")
	}
	endpoint, err := remoteHostEndpoint(printer.Address, "/v1/public/printers/"+url.PathEscape(printer.ID)+suffix)
	if err != nil {
		return "", "", errors.New("invalid remote printer host")
	}
	return endpoint, printer.RemoteToken, nil
}

func remoteHostEndpoint(address, endpointPath string) (string, error) {
	target, err := url.Parse(address)
	if err != nil || target.Scheme != "https" || target.Host == "" || target.User != nil || target.Opaque != "" || target.RawPath != "" || (target.Path != "" && target.Path != "/") || target.ForceQuery || target.RawQuery != "" || target.Fragment != "" || !strings.HasPrefix(endpointPath, "/") {
		return "", errors.New("host has an invalid saved network address")
	}
	return "https://" + target.Host + endpointPath, nil
}

const catalogSyncInterval = 12 * time.Second

func (s *Server) scheduleCatalogSync(state model.State) {
	now := time.Now()
	for _, device := range state.Devices {
		if device.Access != "allowed" || device.Address == "" || device.Fingerprint == "" {
			continue
		}
		credential := device.CatalogToken
		if credential == "" {
			credential = legacyCatalogCredential(device.ID, state.Printers)
		}
		if credential == "" {
			continue
		}
		s.catalogMu.Lock()
		next := s.catalogNext[device.ID]
		if now.Before(next) {
			s.catalogMu.Unlock()
			continue
		}
		s.catalogNext[device.ID] = now.Add(catalogSyncInterval)
		s.catalogMu.Unlock()

		go func(device model.Device, credential string) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			changed, bootstrapped, err := s.syncRemoteCatalog(ctx, device, credential)
			if err != nil {
				log.Printf("event=printer_catalog_sync_failed device_id=%s reason=%q", device.ID, err.Error())
				return
			}
			if changed || bootstrapped {
				log.Printf("event=printer_catalog_synced device_id=%s changed=%t capability_bootstrapped=%t", device.ID, changed, bootstrapped)
			}
		}(device, credential)
	}
}

func legacyCatalogCredential(deviceID string, printers []model.Printer) string {
	for _, printer := range printers {
		if printer.Source != "remote" || printer.HostDeviceID != deviceID || printer.IPPURI == "" {
			continue
		}
		_, token, err := remotePrinterEndpoint(printer, "")
		if err == nil {
			return token
		}
	}
	return ""
}

func (s *Server) syncRemoteCatalog(ctx context.Context, device model.Device, credential string) (bool, bool, error) {
	if credential == "" {
		return false, false, errors.New("missing printer catalog capability")
	}
	endpoint, err := remoteHostEndpoint(device.Address, "/v1/public/catalog")
	if err != nil {
		return false, false, err
	}
	self := s.selfSnapshot()
	encoded, err := json.Marshal(catalogRequest{DeviceID: self.ID, Fingerprint: self.Fingerprint})
	if err != nil {
		return false, false, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return false, false, err
	}
	request.Header.Set("Authorization", "Bearer "+credential)
	request.Header.Set("Content-Type", "application/json")
	response, err := s.clientFor(device, 4*time.Second).Do(request)
	if err != nil {
		return false, false, fmt.Errorf("host unavailable: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return false, false, fmt.Errorf("host returned HTTP %d", response.StatusCode)
	}
	var catalog catalogResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&catalog); err != nil {
		return false, false, errors.New("host returned an invalid printer catalog")
	}
	if catalog.Device.ID != device.ID || catalog.Device.Fingerprint != device.Fingerprint || catalog.CatalogToken == "" || !identity.ValidPublicKey(catalog.Device.PublicKey) || identity.Fingerprint(catalog.Device.PublicKey) != catalog.Device.Fingerprint {
		return false, false, errors.New("host identity changed during printer catalog sync")
	}
	if device.PublicKey != "" && catalog.Device.PublicKey != device.PublicKey {
		return false, false, errors.New("host public key changed during printer catalog sync")
	}
	if device.CatalogToken != "" && catalog.CatalogToken != device.CatalogToken {
		return false, false, errors.New("host changed the printer catalog capability unexpectedly")
	}
	remotePrinters, err := s.validateRemotePrinterCatalog(device, catalog.Printers)
	if err != nil {
		return false, false, err
	}
	newIDs := make([]string, 0, len(catalog.Printers))
	for _, printer := range remotePrinters {
		newIDs = append(newIDs, printer.ID)
	}
	changed := !sameStringSet(device.PrinterIDs, newIDs)
	metadataChanged := false
	for _, printer := range remotePrinters {
		stored, err := s.store.Printer(printer.ID)
		if err != nil || stored.Source != "remote" {
			continue
		}
		labelChanged := stored.DisplayName != printer.DisplayName
		endpointChanged := stored.IPPURI != printer.IPPURI
		connectionChanged := stored.Address != printer.Address || stored.RemoteToken != printer.RemoteToken
		metadataChanged = metadataChanged || labelChanged || endpointChanged || connectionChanged
		if stored.SystemName == "" || (!labelChanged && !endpointChanged) {
			continue
		}
		if err := s.system.ReconfigureRemote(stored.SystemName, printer.DisplayName, stored.IPPURI, printer.IPPURI); err != nil {
			if endpointChanged {
				return false, false, fmt.Errorf("update installed printer endpoint: %w", err)
			}
			log.Printf("event=printer_label_refresh_failed printer_id=%s reason=%q", stored.ID, err.Error())
		}
	}
	bootstrapped := device.CatalogToken == "" && catalog.CatalogToken != ""
	device.OwnerName = catalog.Device.OwnerName
	device.Hostname = catalog.Device.Hostname
	device.PublicKey = catalog.Device.PublicKey
	device.CatalogToken = catalog.CatalogToken
	device.Status = "online"
	device.Access = "allowed"
	device.LastSeen = time.Now().UTC().Format(time.RFC3339)
	if err := s.store.UpsertDevice(device); err != nil {
		return false, false, err
	}
	if err := s.store.UpsertRemotePrinters(device, remotePrinters); err != nil {
		return false, false, err
	}
	return changed || metadataChanged, bootstrapped, nil
}

func sameStringSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	counts := make(map[string]int, len(left))
	for _, value := range left {
		counts[value]++
	}
	for _, value := range right {
		if counts[value] == 0 {
			return false
		}
		counts[value]--
	}
	return true
}

func (s *Server) validateRemotePrinterCatalog(device model.Device, items []pairingPrinter) ([]model.Printer, error) {
	if _, err := remoteHostEndpoint(device.Address, "/v1/public/catalog"); err != nil {
		return nil, err
	}
	if len(items) > 512 {
		return nil, errors.New("host returned too many shared printers")
	}
	printers := make([]model.Printer, 0, len(items))
	seenIDs := make(map[string]bool, len(items))
	for _, item := range items {
		printer := item.Printer
		printer.RemoteToken = item.CapabilityToken
		printer.Address = device.Address
		printer.IPPURI = fmt.Sprintf("ipp://127.0.0.1:%d/ipp-bridge/%s/%s", s.ippProxyPort, url.PathEscape(device.ID), url.PathEscape(printer.ID))
		if printer.ID == "" || len(printer.ID) > 128 || printer.RemoteToken == "" || len(printer.RemoteToken) > 512 || seenIDs[printer.ID] {
			return nil, errors.New("host returned an incomplete printer catalog")
		}
		if _, _, err := remotePrinterEndpoint(printer, ""); err != nil {
			return nil, errors.New("host returned an invalid printer capability")
		}
		seenIDs[printer.ID] = true
		printers = append(printers, printer)
	}
	return printers, nil
}

type pairingRequest struct {
	PIN    string       `json:"pin"`
	Device model.Device `json:"device"`
}

type pairingResponse struct {
	Device       model.Device     `json:"device"`
	Printers     []pairingPrinter `json:"printers"`
	CatalogToken string           `json:"catalogToken"`
}

type pairingPrinter struct {
	model.Printer
	CapabilityToken string `json:"capabilityToken"`
}

type catalogRequest struct {
	DeviceID    string `json:"deviceId"`
	Fingerprint string `json:"fingerprint"`
}

type catalogResponse struct {
	Device       model.Device     `json:"device"`
	Printers     []pairingPrinter `json:"printers"`
	CatalogToken string           `json:"catalogToken"`
}

type publicInfoResponse struct {
	Device struct {
		ID          string `json:"id"`
		OwnerName   string `json:"ownerName"`
		Hostname    string `json:"hostname"`
		Fingerprint string `json:"fingerprint"`
		PublicKey   string `json:"publicKey"`
	} `json:"device"`
	ProtocolVersion int `json:"protocolVersion"`
}

type identityProofRequest struct {
	Nonce string `json:"nonce"`
}

type identityProofResponse struct {
	DeviceID    string `json:"deviceId"`
	Fingerprint string `json:"fingerprint"`
	PublicKey   string `json:"publicKey"`
	Address     string `json:"address"`
	Nonce       string `json:"nonce"`
	Signature   string `json:"signature"`
}

func identityProofMessage(deviceID, fingerprint, address, nonce string) []byte {
	return []byte(strings.Join([]string{"relayprint-identity-proof-v1", deviceID, fingerprint, address, nonce}, "\n"))
}

func localRequestAddress(hostPort string) (string, bool) {
	host, port, err := net.SplitHostPort(hostPort)
	if err != nil || port == "" {
		return "", false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil || (!ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()) {
		return "", false
	}
	if ip.IsLoopback() {
		return "https://" + net.JoinHostPort(ip.String(), port), true
	}
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return "", false
	}
	for _, address := range addresses {
		candidate, _, parseErr := net.ParseCIDR(address.String())
		if parseErr == nil && candidate.Equal(ip) {
			return "https://" + net.JoinHostPort(ip.String(), port), true
		}
	}
	return "", false
}

func (s *Server) identityProof(w http.ResponseWriter, r *http.Request) {
	var body identityProofRequest
	if err := decodeJSON(r, &body); err != nil || len(body.Nonce) < 32 || len(body.Nonce) > 128 {
		s.writeError(w, http.StatusBadRequest, errors.New("invalid identity challenge"))
		return
	}
	address, ok := localRequestAddress(r.Host)
	if !ok {
		log.Printf("event=identity_proof_rejected reason=non_local_host remote=%s", remoteHost(r.RemoteAddr))
		s.writeError(w, http.StatusBadRequest, errors.New("identity challenge used an invalid local endpoint"))
		return
	}
	self := s.selfSnapshot()
	message := identityProofMessage(self.ID, self.Fingerprint, address, body.Nonce)
	signature, err := s.store.SignIdentity(message)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, errors.New("identity proof is unavailable"))
		return
	}
	s.writeJSON(w, http.StatusOK, identityProofResponse{
		DeviceID: self.ID, Fingerprint: self.Fingerprint, PublicKey: self.PublicKey,
		Address: address, Nonce: body.Nonce, Signature: signature,
	})
}

func (s *Server) verifyDeviceEndpoint(existing, candidate model.Device, method string) {
	verificationKey := existing.PublicKey
	if verificationKey == "" && identity.ValidPublicKey(candidate.PublicKey) && identity.Fingerprint(candidate.PublicKey) == existing.Fingerprint {
		verificationKey = candidate.PublicKey
	}
	if verificationKey == "" {
		return
	}
	nonce, err := identity.Token()
	if err != nil {
		return
	}
	encoded, err := json.Marshal(identityProofRequest{Nonce: nonce})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(candidate.Address, "/")+"/v1/public/identity-proof", bytes.NewReader(encoded))
	if err != nil {
		return
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := s.clientFor(existing, 3*time.Second).Do(request)
	if err != nil {
		log.Printf("event=device_endpoint_rebind_rejected method=%s device_id=%s reason=proof_unavailable", method, candidate.ID)
		return
	}
	defer response.Body.Close()
	var proof identityProofResponse
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&proof) != nil {
		log.Printf("event=device_endpoint_rebind_rejected method=%s device_id=%s reason=invalid_proof", method, candidate.ID)
		return
	}
	expectedAddress := strings.TrimRight(candidate.Address, "/")
	message := identityProofMessage(existing.ID, existing.Fingerprint, expectedAddress, nonce)
	if proof.DeviceID != existing.ID || proof.Fingerprint != existing.Fingerprint || proof.PublicKey != verificationKey || proof.Address != expectedAddress || proof.Nonce != nonce || !identity.Verify(verificationKey, message, proof.Signature) {
		log.Printf("event=device_endpoint_rebind_rejected method=%s device_id=%s reason=signature_mismatch", method, candidate.ID)
		return
	}
	current, err := s.store.Device(existing.ID)
	if err != nil || current.Access != "allowed" || (current.PublicKey != "" && current.PublicKey != verificationKey) || current.Fingerprint != existing.Fingerprint {
		return
	}
	current.PublicKey = verificationKey
	current.OwnerName = candidate.OwnerName
	current.Hostname = candidate.Hostname
	current.IP = candidate.IP
	current.Address = candidate.Address
	current.Status = "online"
	current.LastSeen = time.Now().UTC().Format(time.RFC3339)
	if err := s.store.UpsertDevice(current); err != nil {
		log.Printf("event=device_endpoint_rebind_failed device_id=%s reason=store_failed", candidate.ID)
		return
	}
	log.Printf("event=device_endpoint_rebound method=%s device_id=%s address=%s", method, candidate.ID, candidate.Address)
	if state, err := s.store.State(s.selfSnapshot()); err == nil {
		s.catalogMu.Lock()
		delete(s.catalogNext, candidate.ID)
		s.catalogMu.Unlock()
		s.scheduleCatalogSync(state)
	}
}

func (s *Server) probeDevice(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Address string `json:"address"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	address, ip, err := normalizeManualAddress(body.Address)
	if err != nil {
		log.Printf("event=manual_device_probe_rejected reason=invalid_address")
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, address+"/v1/public/info", nil)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	response, err := s.clientFor(model.Device{}, 3*time.Second).Do(request)
	if err != nil {
		log.Printf("event=manual_device_probe_failed address=%s", address)
		s.writeError(w, http.StatusBadGateway, fmt.Errorf("RelayPrint did not respond at %s: %w", address, err))
		return
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		s.writeError(w, http.StatusBadGateway, fmt.Errorf("RelayPrint probe returned HTTP %d", response.StatusCode))
		return
	}
	var info publicInfoResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&info); err != nil {
		s.writeError(w, http.StatusBadGateway, errors.New("the computer returned an invalid RelayPrint identity"))
		return
	}
	if s.remote == nil {
		if err := securetransport.ValidateResponseIdentity(response, info.Device.PublicKey, info.Device.Fingerprint); err != nil {
			s.writeError(w, http.StatusConflict, errors.New("the address returned a TLS identity that does not match RelayPrint"))
			return
		}
	}
	self := s.selfSnapshot()
	if info.ProtocolVersion != publicProtocolVersion || info.Device.ID == "" || info.Device.ID == self.ID || info.Device.Fingerprint == "" || info.Device.OwnerName == "" || info.Device.Hostname == "" || len(info.Device.ID) > 128 || len(info.Device.Fingerprint) > 256 || !identity.ValidPublicKey(info.Device.PublicKey) || identity.Fingerprint(info.Device.PublicKey) != info.Device.Fingerprint {
		s.writeError(w, http.StatusConflict, errors.New("the address is not a compatible RelayPrint computer"))
		return
	}
	device := model.Device{
		ID: info.Device.ID, OwnerName: info.Device.OwnerName, Hostname: info.Device.Hostname,
		IP: ip, Address: address, Fingerprint: info.Device.Fingerprint, PublicKey: info.Device.PublicKey,
		Status: "online", Access: "discovered", PrinterIDs: []string{}, LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	s.ObserveDiscoveredDevice(device, "manual")
	log.Printf("event=manual_device_discovered device_id=%s address=%s", device.ID, address)
	s.state(w, nil)
}

func normalizeManualAddress(raw string) (string, string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", "", errors.New("enter a private or IPv4 link-local LAN address")
	}
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Host == "" || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", "", errors.New("use an IP address with an optional port, for example 192.168.1.44:53843")
	}
	host := parsed.Hostname()
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || (!ip.IsPrivate() && !isAllowedIPv4LinkLocal(ip)) {
		return "", "", errors.New("only private or IPv4 link-local LAN addresses are allowed")
	}
	port := 53843
	if parsed.Port() != "" {
		port, err = strconv.Atoi(parsed.Port())
		if err != nil || port != 53843 {
			return "", "", errors.New("manual RelayPrint probes use LAN port 53843")
		}
	}
	return "https://" + net.JoinHostPort(ip.String(), strconv.Itoa(port)), ip.String(), nil
}

func isAllowedIPv4LinkLocal(ip net.IP) bool {
	ipv4 := ip.To4()
	if ipv4 == nil || !ip.IsLinkLocalUnicast() {
		return false
	}
	// These addresses are widely used by cloud/container metadata services and
	// are never valid RelayPrint peers.
	return !(ipv4[0] == 169 && ipv4[1] == 254 && ((ipv4[2] == 169 && ipv4[3] == 254) || (ipv4[2] == 170 && ipv4[3] == 2)))
}

func (s *Server) clientFor(device model.Device, timeout time.Duration) *http.Client {
	if s.remote != nil {
		client := *s.remote
		client.Timeout = timeout
		if client.CheckRedirect == nil {
			client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
		}
		return &client
	}
	return securetransport.Client(device.PublicKey, device.Fingerprint, timeout)
}

func (s *Server) acceptPairing(w http.ResponseWriter, r *http.Request) {
	var body pairingRequest
	if err := decodeJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	self := s.selfSnapshot()
	if body.Device.ID == "" || body.Device.ID == self.ID || body.Device.Fingerprint == "" || !identity.ValidPublicKey(body.Device.PublicKey) || identity.Fingerprint(body.Device.PublicKey) != body.Device.Fingerprint {
		s.writeError(w, http.StatusBadRequest, errors.New("invalid requester identity"))
		return
	}
	if existing, err := s.store.Device(body.Device.ID); err == nil {
		if (existing.Access == "allowed" || existing.Access == "blocked") && existing.Fingerprint != body.Device.Fingerprint {
			s.writeError(w, http.StatusConflict, errors.New("paired device identity changed; forget the old device before pairing again"))
			return
		}
		body.Device.IP = existing.IP
		body.Device.Address = existing.Address
	}
	newPIN, err := s.store.ConsumePairingPIN(remoteHost(r.RemoteAddr), body.PIN, time.Now())
	if err != nil {
		if errors.Is(err, store.ErrPairingRateLimited) {
			w.Header().Set("Retry-After", strconv.Itoa(int((10*time.Minute)/time.Second)))
			log.Printf("event=pairing_rejected reason=rate_limited remote=%s", remoteHost(r.RemoteAddr))
			s.writeError(w, http.StatusTooManyRequests, err)
			return
		}
		if errors.Is(err, store.ErrInvalidPairingPIN) {
			log.Printf("event=pairing_rejected reason=invalid_code remote=%s", remoteHost(r.RemoteAddr))
			s.writeError(w, http.StatusForbidden, err)
			return
		}
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.selfMu.Lock()
	s.self.PairingPIN = newPIN
	s.selfMu.Unlock()
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && body.Device.IP == "" {
		body.Device.IP = host
	}
	body.Device.Status = "online"
	body.Device.Access = "discovered"
	body.Device.LastSeen = time.Now().UTC().Format(time.RFC3339)
	if err := s.store.UpsertDevice(body.Device); err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.store.CompleteDevicePairing(body.Device.ID); err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	printers, err := s.sharedPrinterCatalog(body.Device.ID)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	catalogToken, err := s.store.EnsureDeviceCatalogToken(body.Device.ID)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	hostDevice := model.Device{
		ID: self.ID, OwnerName: self.OwnerName, Hostname: self.Hostname, Fingerprint: self.Fingerprint, PublicKey: self.PublicKey,
		Status: "online", Access: "allowed", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	log.Printf("event=pairing_accepted device_id=%s printer_count=%d remote=%s", body.Device.ID, len(printers), remoteHost(r.RemoteAddr))
	s.writeJSON(w, http.StatusOK, pairingResponse{Device: hostDevice, Printers: printers, CatalogToken: catalogToken})
}

func (s *Server) publicCatalog(w http.ResponseWriter, r *http.Request) {
	var body catalogRequest
	if err := decodeJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	device, err := s.store.Device(body.DeviceID)
	if err != nil || body.DeviceID == "" || body.Fingerprint == "" || device.Fingerprint != body.Fingerprint {
		log.Printf("event=printer_catalog_rejected reason=invalid_device remote=%s", remoteHost(r.RemoteAddr))
		s.writeError(w, http.StatusForbidden, errors.New("invalid catalog capability"))
		return
	}
	provided := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	catalogToken, bootstrapped, err := s.store.AuthorizeDeviceCatalog(body.DeviceID, provided)
	if err != nil {
		log.Printf("event=printer_catalog_rejected reason=invalid_capability device_id=%s remote=%s", body.DeviceID, remoteHost(r.RemoteAddr))
		s.writeError(w, http.StatusForbidden, errors.New("invalid catalog capability"))
		return
	}
	printers, err := s.sharedPrinterCatalog(body.DeviceID)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	self := s.selfSnapshot()
	hostDevice := model.Device{
		ID: self.ID, OwnerName: self.OwnerName, Hostname: self.Hostname, Fingerprint: self.Fingerprint, PublicKey: self.PublicKey,
		Status: "online", Access: "allowed", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if bootstrapped {
		log.Printf("event=printer_catalog_capability_bootstrapped device_id=%s", body.DeviceID)
	}
	s.writeJSON(w, http.StatusOK, catalogResponse{Device: hostDevice, Printers: printers, CatalogToken: catalogToken})
}

func (s *Server) sharedPrinterCatalog(deviceID string) ([]pairingPrinter, error) {
	state, err := s.store.State(s.selfSnapshot())
	if err != nil {
		return nil, err
	}
	printers := make([]pairingPrinter, 0)
	for _, printer := range state.Printers {
		if printer.Source != "local" || !printer.Shared {
			continue
		}
		token, err := s.store.EnsurePrinterGrant(printer.ID, deviceID)
		if err != nil {
			return nil, err
		}
		printer.SystemName = ""
		printers = append(printers, pairingPrinter{Printer: printer, CapabilityToken: token})
	}
	return printers, nil
}

func (s *Server) pairDevice(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PIN string `json:"pin"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	device, err := s.store.Device(r.PathValue("id"))
	if err != nil {
		s.writeError(w, http.StatusNotFound, errors.New("discovered device not found"))
		return
	}
	ip := net.ParseIP(device.IP)
	if ip == nil || !(ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
		s.writeError(w, http.StatusBadRequest, errors.New("pairing target is not a local network address"))
		return
	}
	endpoint, err := remoteHostEndpoint(device.Address, "/v1/public/pair")
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	self := s.selfSnapshot()
	requestBody := pairingRequest{
		PIN: body.PIN,
		Device: model.Device{
			ID: self.ID, OwnerName: self.OwnerName, Hostname: self.Hostname, Fingerprint: self.Fingerprint, PublicKey: self.PublicKey,
			Status: "online", Access: "discovered", LastSeen: time.Now().UTC().Format(time.RFC3339),
		},
	}
	encoded, err := json.Marshal(requestBody)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := s.clientFor(device, 7*time.Second).Do(request)
	if err != nil {
		s.writeError(w, http.StatusBadGateway, fmt.Errorf("pairing request failed: %w", err))
		return
	}
	defer response.Body.Close()
	var pair pairingResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&pair); err != nil {
		s.writeError(w, http.StatusBadGateway, errors.New("pairing host returned an invalid response"))
		return
	}
	if response.StatusCode != http.StatusOK {
		s.writeError(w, response.StatusCode, errors.New("pairing was rejected by the host"))
		return
	}
	if pair.Device.ID != device.ID || pair.Device.Fingerprint != device.Fingerprint || pair.CatalogToken == "" || len(pair.CatalogToken) > 512 || !identity.ValidPublicKey(pair.Device.PublicKey) || identity.Fingerprint(pair.Device.PublicKey) != pair.Device.Fingerprint || (device.PublicKey != "" && pair.Device.PublicKey != device.PublicKey) {
		s.writeError(w, http.StatusConflict, errors.New("pairing identity does not match the discovered host"))
		return
	}
	remotePrinters, err := s.validateRemotePrinterCatalog(device, pair.Printers)
	if err != nil {
		s.writeError(w, http.StatusBadGateway, err)
		return
	}
	pair.Device.IP = device.IP
	pair.Device.Address = device.Address
	pair.Device.Access = "allowed"
	pair.Device.CatalogToken = pair.CatalogToken
	if err := s.store.UpsertDevice(pair.Device); err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.store.UpsertRemotePrinters(pair.Device, remotePrinters); err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	log.Printf("event=pairing_completed device_id=%s printer_count=%d", pair.Device.ID, len(remotePrinters))
	s.state(w, nil)
}

func (s *Server) deviceAccess(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Access string `json:"access"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.SetDeviceAccess(r.PathValue("id"), body.Access); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	log.Printf("event=device_access device_id=%s access=%s", r.PathValue("id"), body.Access)
	s.state(w, nil)
}

func (s *Server) forgetDevice(w http.ResponseWriter, r *http.Request) {
	deviceID := r.PathValue("id")
	if _, err := s.store.Device(deviceID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			s.writeError(w, http.StatusNotFound, errors.New("device not found"))
			return
		}
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	queues, err := s.store.InstalledRemoteQueuesForDevice(deviceID)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	removedQueues := 0
	for _, queue := range queues {
		installed, err := s.system.IsInstalled(queue)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
		if !installed {
			continue
		}
		if err := s.system.RemoveRemote(queue); err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
		removedQueues++
	}
	if err := s.store.ForgetDevice(deviceID); err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	log.Printf("event=device_forgotten device_id=%s removed_queues=%d", deviceID, removedQueues)
	s.state(w, nil)
}

func (s *Server) createJob(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PrinterID    string `json:"printerId"`
		DocumentName string `json:"documentName"`
		FilePath     string `json:"filePath"`
		Copies       int    `json:"copies"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	printer, err := s.store.Printer(body.PrinterID)
	if err != nil {
		s.writeError(w, http.StatusNotFound, errors.New("printer not found"))
		return
	}
	if body.FilePath == "" {
		s.writeError(w, http.StatusBadRequest, errors.New("file path is required"))
		return
	}
	ownedPath, err := printqueue.ResolveOwnedFile(s.spoolDir, body.FilePath)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, errors.New("print file must be an agent-owned spool file"))
		return
	}
	info, err := os.Stat(ownedPath)
	if err != nil || !info.Mode().IsRegular() {
		s.writeError(w, http.StatusBadRequest, errors.New("print file is not a readable regular file"))
		return
	}
	if info.Size() > 100*1024*1024 {
		s.writeError(w, http.StatusRequestEntityTooLarge, errors.New("print file exceeds 100 MB"))
		return
	}
	documentName := strings.TrimSpace(body.DocumentName)
	if documentName == "" {
		documentName = filepath.Base(ownedPath)
	}
	job := model.Job{
		PrinterID: printer.ID, PrinterName: printer.DisplayName, OwnerDeviceID: s.self.ID, OwnerName: s.self.OwnerName,
		DocumentName: documentName, FilePath: ownedPath, Copies: body.Copies, Status: "queued",
	}
	job.ID, err = identity.RandomID("job")
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.store.CreateJobLimited(job, 10); err != nil {
		if errors.Is(err, store.ErrActiveJobLimit) {
			s.writeError(w, http.StatusTooManyRequests, errors.New("this device already has 10 active jobs for the printer"))
			return
		}
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	log.Printf("event=job_created job_id=%s printer_id=%s source=%s copies=%d", job.ID, printer.ID, printer.Source, job.Copies)
	state, _ := s.store.State(s.self)
	go s.queue.Run(job.ID, printer, ownedPath, body.Copies)
	s.writeJSON(w, http.StatusAccepted, state)
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("id")
	job, err := s.store.Job(jobID)
	if err == nil {
		if err := s.queue.Cancel(job.ID, "", true); err != nil {
			s.writeCancelError(w, err)
			return
		}
		log.Printf("event=job_cancelled job_id=%s channel=local", jobID)
		s.state(w, r)
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.forwardLegacyRemoteCancel(r.Context(), jobID); err != nil {
		s.writeCancelError(w, err)
		return
	}
	log.Printf("event=job_cancelled job_id=%s channel=remote", jobID)
	s.state(w, r)
}

func (s *Server) cancelPrinterJob(w http.ResponseWriter, r *http.Request) {
	printerID := r.PathValue("printerID")
	jobID := r.PathValue("jobID")
	printer, err := s.store.Printer(printerID)
	if err != nil {
		s.writeAPIError(w, http.StatusNotFound, "printer_not_found", "Printer was not found on this computer")
		return
	}
	if printer.Source == "local" {
		job, err := s.store.Job(jobID)
		if err != nil || job.PrinterID != printer.ID {
			s.writeAPIError(w, http.StatusNotFound, "job_not_found", "Print job was not found for this printer")
			return
		}
		if err := s.queue.Cancel(job.ID, "", true); err != nil {
			s.writeCancelError(w, err)
			return
		}
		log.Printf("event=job_cancelled job_id=%s printer_id=%s channel=local", jobID, printerID)
		s.writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
		return
	}
	if printer.Source != "remote" || printer.IPPURI == "" {
		s.writeAPIError(w, http.StatusConflict, "printer_unavailable", "Remote printer is not available")
		return
	}
	if err := s.forwardRemoteCancel(r.Context(), printer, jobID); err != nil {
		s.writeCancelError(w, err)
		return
	}
	log.Printf("event=job_cancelled job_id=%s printer_id=%s host_device_id=%s channel=remote", jobID, printerID, printer.HostDeviceID)
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

func (s *Server) forwardLegacyRemoteCancel(ctx context.Context, jobID string) error {
	state, err := s.store.State(s.selfSnapshot())
	if err != nil {
		return err
	}
	for _, printer := range state.Printers {
		if printer.Source != "remote" || printer.IPPURI == "" {
			continue
		}
		err := s.forwardRemoteCancel(ctx, printer, jobID)
		if err == nil {
			return nil
		}
		var remoteErr *remoteCancelError
		if !errors.As(err, &remoteErr) || remoteErr.Status != http.StatusNotFound {
			return err
		}
	}
	return printqueue.ErrJobNotFound
}

type remoteCancelError struct {
	Status  int
	Code    string
	Message string
}

func (e *remoteCancelError) Error() string { return e.Message }

func (s *Server) forwardRemoteCancel(ctx context.Context, printer model.Printer, jobID string) error {
	endpoint, token, err := remotePrinterEndpoint(printer, "/jobs/"+url.PathEscape(jobID)+"/cancel")
	if err != nil {
		return &remoteCancelError{Status: http.StatusBadGateway, Code: "invalid_remote_printer", Message: "Remote printer connection is invalid"}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	log.Printf("event=remote_cancel_forwarded job_id=%s printer_id=%s host_device_id=%s", jobID, printer.ID, printer.HostDeviceID)
	device, deviceErr := s.store.Device(printer.HostDeviceID)
	if deviceErr != nil {
		return &remoteCancelError{Status: http.StatusServiceUnavailable, Code: "host_unavailable", Message: "Printer host is unavailable"}
	}
	response, err := s.clientFor(device, 4*time.Second).Do(request)
	if err != nil {
		log.Printf("event=remote_cancel_failed job_id=%s printer_id=%s reason=host_unreachable", jobID, printer.ID)
		return &remoteCancelError{Status: http.StatusServiceUnavailable, Code: "host_unreachable", Message: "Printer host is unavailable"}
	}
	defer response.Body.Close()
	var payload struct {
		Code    string `json:"code"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&payload)
	log.Printf("event=remote_cancel_response job_id=%s printer_id=%s host_device_id=%s status=%d code=%s", jobID, printer.ID, printer.HostDeviceID, response.StatusCode, payload.Code)
	if response.StatusCode == http.StatusOK {
		return nil
	}
	message := strings.TrimSpace(payload.Message)
	if message == "" {
		message = strings.TrimSpace(payload.Error)
	}
	if message == "" {
		message = "Printer host rejected the cancellation request"
	}
	code := payload.Code
	if code == "" {
		code = "remote_cancel_failed"
	}
	return &remoteCancelError{Status: response.StatusCode, Code: code, Message: message}
}

func (s *Server) updateOwner(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OwnerName string `json:"ownerName"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.UpdateOwner(body.OwnerName); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	s.selfMu.Lock()
	s.self.OwnerName = strings.TrimSpace(body.OwnerName)
	s.selfMu.Unlock()
	log.Printf("event=owner_updated")
	s.state(w, nil)
}

func (s *Server) rotatePIN(w http.ResponseWriter, _ *http.Request) {
	pin, err := s.store.RotatePIN()
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.selfMu.Lock()
	s.self.PairingPIN = pin
	s.selfMu.Unlock()
	log.Printf("event=pairing_code_rotated")
	s.state(w, nil)
}

func (s *Server) selfSnapshot() model.SelfDevice {
	s.selfMu.RLock()
	defer s.selfMu.RUnlock()
	return s.self
}

func decodeJSON(r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("encode response: %v", err)
	}
}

func (s *Server) writeError(w http.ResponseWriter, status int, err error) {
	s.writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (s *Server) writeAPIError(w http.ResponseWriter, status int, code, message string) {
	s.writeJSON(w, status, map[string]string{"code": code, "error": message, "message": message})
}

func (s *Server) writeCancelError(w http.ResponseWriter, err error) {
	var remoteErr *remoteCancelError
	if errors.As(err, &remoteErr) {
		s.writeAPIError(w, remoteErr.Status, remoteErr.Code, remoteErr.Message)
		return
	}
	var nativeErr *printqueue.NativeCancelError
	if errors.As(err, &nativeErr) {
		s.writeAPIError(w, http.StatusBadGateway, "native_cancel_failed", nativeErr.Error())
		return
	}
	switch {
	case errors.Is(err, printqueue.ErrJobNotFound):
		s.writeAPIError(w, http.StatusNotFound, "job_not_found", "Print job was not found")
	case errors.Is(err, printqueue.ErrJobNotActive):
		s.writeAPIError(w, http.StatusConflict, "job_not_active", err.Error())
	default:
		s.writeAPIError(w, http.StatusInternalServerError, "cancel_failed", "Print job could not be cancelled")
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusRecorder) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

func (s *Server) accessLog(channel string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		recorder := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(recorder, r)
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		if channel == "lan" && s.network != nil {
			if ip := net.ParseIP(remoteHost(r.RemoteAddr)); ip != nil && !ip.IsLoopback() && (ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
				s.network.MarkInbound()
			}
		}
		quietPoll := (r.Method == http.MethodGet && (r.URL.Path == "/health" || r.URL.Path == "/v1/state" || r.URL.Path == "/v1/public/info")) ||
			(channel == "lan" && r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/ipp/"))
		if quietPoll && status < http.StatusBadRequest {
			return
		}
		log.Printf("event=http_request channel=%s method=%s path=%s status=%d duration_ms=%d remote=%s", channel, r.Method, sanitizeLogPath(r.URL.Path), status, time.Since(started).Milliseconds(), remoteHost(r.RemoteAddr))
	})
}

func sanitizeLogPath(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) >= 3 && parts[0] == "ipp" {
		return "/ipp/" + parts[1] + "/[redacted]"
	}
	return path
}

func remoteHost(address string) string {
	host, _, err := net.SplitHostPort(address)
	if err == nil {
		return host
	}
	return address
}
