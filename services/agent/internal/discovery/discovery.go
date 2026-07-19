package discovery

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/grandcat/zeroconf"

	"relayprint/services/agent/internal/model"
)

const (
	ServiceType            = "_relayprint._tcp"
	DefaultLANPort         = 53843
	DiscoveryPort          = 53844
	ProtocolVersion        = 3
	verificationTTL        = 45 * time.Second
	verificationLimit      = 24
	verificationCacheLimit = 1024
)

var errBrowseChannelClosed = errors.New("mDNS browse channel closed")

type Events struct {
	OnMethodStarted func(string)
	OnMethodError   func(string, error)
	OnEntry         func(model.Device, bool)
}

type Service struct {
	server               *zeroconf.Server
	udp                  *udpDiscovery
	mdnsCancel           context.CancelFunc
	cancel               context.CancelFunc
	ctx                  context.Context
	self                 model.SelfDevice
	lanPort              int
	onDevice             func(model.Device, string)
	events               Events
	scanNow              chan struct{}
	methodsMu            sync.Mutex
	methods              map[string]bool
	recentMu             sync.Mutex
	recent               map[string]time.Time
	verifySlots          chan struct{}
	httpClient           *http.Client
	listInterfaces       func() ([]lanInterface, error)
	selectScanInterfaces func([]lanInterface) ([]lanInterface, string)
	networkMu            sync.Mutex
	networkSignature     string
	scanPlanMu           sync.Mutex
	scanPlanSignature    string
	closed               bool
}

func Start(parent context.Context, self model.SelfDevice, port int, onDevice func(model.Device, string), events Events) (*Service, error) {
	ctx, cancel := context.WithCancel(parent)
	service := &Service{
		cancel:               cancel,
		ctx:                  ctx,
		self:                 self,
		lanPort:              port,
		onDevice:             onDevice,
		events:               events,
		scanNow:              make(chan struct{}, 1),
		methods:              map[string]bool{},
		recent:               map[string]time.Time{},
		verifySlots:          make(chan struct{}, verificationLimit),
		listInterfaces:       listLANInterfaces,
		selectScanInterfaces: preferredScanInterfaces,
	}

	interfaces, interfaceErr := service.currentLANInterfaces()
	if interfaceErr == nil {
		service.networkSignature = lanInterfacesSignature(interfaces)
	}
	mdnsErr := service.startMDNS()
	udpErr := interfaceErr
	if interfaceErr == nil {
		udpErr = service.startUDP(interfaces)
	}
	go service.scanLoop()

	if service.server == nil && service.udp == nil && !service.hasHealthyMethod() {
		cancel()
		causes := make([]error, 0, 3)
		if mdnsErr != nil {
			causes = append(causes, fmt.Errorf("mDNS unavailable: %w", mdnsErr))
		}
		if udpErr != nil {
			causes = append(causes, fmt.Errorf("UDP discovery unavailable: %w", udpErr))
		}
		if interfaceErr != nil {
			causes = append(causes, fmt.Errorf("subnet discovery unavailable: %w", interfaceErr))
		}
		if len(causes) == 0 {
			causes = append(causes, errors.New("no discovery method could start"))
		}
		return nil, errors.Join(causes...)
	}
	if mdnsErr != nil {
		log.Printf("event=discovery_method_unavailable method=mdns error=%s", sanitizeLogValue(mdnsErr.Error()))
	}
	if udpErr != nil {
		log.Printf("event=discovery_method_unavailable method=udp-multicast error=%s", sanitizeLogValue(udpErr.Error()))
	}
	return service, nil
}

func (s *Service) startMDNS() error {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	return s.restartMDNSLocked()
}

func (s *Service) restartMDNSLocked() error {
	if s.mdnsCancel != nil {
		s.mdnsCancel()
		s.mdnsCancel = nil
	}
	if s.server != nil {
		s.server.Shutdown()
		s.server = nil
	}
	browseCtx, browseCancel := context.WithCancel(s.ctx)
	s.mdnsCancel = browseCancel
	var advertiseErr error
	if s.hostingEnabled() {
		txt := []string{
			"id=" + s.self.ID,
			"owner=" + s.self.OwnerName,
			"host=" + s.self.Hostname,
			"fp=" + s.self.Fingerprint,
			"pk=" + s.self.PublicKey,
			"v=" + strconv.Itoa(ProtocolVersion),
		}
		server, err := zeroconf.Register(s.self.OwnerName+" — "+s.self.Hostname, ServiceType, "local.", s.lanPort, txt, nil)
		if err != nil {
			advertiseErr = fmt.Errorf("advertise RelayPrint: %w", err)
		} else {
			s.server = server
		}
	}
	// Browsing remains useful in client-only mode when the fixed host port is
	// unavailable. It never requires this device to advertise an endpoint.
	go s.browseMDNS(browseCtx)
	return advertiseErr
}

func (s *Service) hostingEnabled() bool {
	return s.lanPort > 0
}

func (s *Service) Close() {
	s.cancel()
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	if s.mdnsCancel != nil {
		s.mdnsCancel()
		s.mdnsCancel = nil
	}
	if s.udp != nil {
		_ = s.udp.packet.Close()
		s.udp = nil
	}
	if s.server != nil {
		s.server.Shutdown()
		s.server = nil
	}
}

func (s *Service) ScanNow() {
	s.clearVerificationPort(DefaultLANPort)
	if s.ctx != nil {
		_, _ = s.refreshNetwork()
	}
	s.networkMu.Lock()
	udp := s.udp
	s.networkMu.Unlock()
	if udp != nil && s.hostingEnabled() {
		go udp.announce("announce")
	}
	select {
	case s.scanNow <- struct{}{}:
	default:
	}
}

func (s *Service) clearVerificationPort(port int) {
	s.recentMu.Lock()
	defer s.recentMu.Unlock()
	wanted := strconv.Itoa(port)
	for endpoint := range s.recent {
		_, endpointPort, err := net.SplitHostPort(endpoint)
		if err == nil && endpointPort == wanted {
			delete(s.recent, endpoint)
		}
	}
}

func (s *Service) browseMDNS(serviceCtx context.Context) {
	for serviceCtx.Err() == nil {
		browseCtx, cancel := context.WithCancel(serviceCtx)
		resolver, err := zeroconf.NewResolver(nil)
		if err != nil {
			cancel()
			s.methodFailed("mdns", err)
			if !waitForRetry(serviceCtx) {
				return
			}
			continue
		}
		entries := make(chan *zeroconf.ServiceEntry)
		if err := resolver.Browse(browseCtx, ServiceType, "local.", entries); err != nil {
			cancel()
			s.methodFailed("mdns", err)
			if !waitForRetry(serviceCtx) {
				return
			}
			continue
		}
		s.methodStarted("mdns")

		restart := false
		for !restart {
			select {
			case <-serviceCtx.Done():
				cancel()
				return
			case entry, ok := <-entries:
				if !ok {
					restart = true
					s.methodFailed("mdns", errBrowseChannelClosed)
					continue
				}
				device := entryToDevice(entry)
				if ip := net.ParseIP(device.IP); device.ID != "" && ip != nil {
					expected := discoveryPacket{Type: "announce", ProtocolVersion: ProtocolVersion, Port: entry.Port}
					expected.Device.ID = device.ID
					expected.Device.OwnerName = device.OwnerName
					expected.Device.Hostname = device.Hostname
					expected.Device.Fingerprint = device.Fingerprint
					expected.Device.PublicKey = device.PublicKey
					s.scheduleVerification(ip, entry.Port, &expected, "mdns")
				}
			}
		}
		cancel()
		if !waitForRetry(serviceCtx) {
			return
		}
	}
}

func (s *Service) emit(device model.Device, method string) {
	self := device.ID == s.self.ID
	if s.events.OnEntry != nil {
		s.events.OnEntry(device, self)
	}
	if !self && s.onDevice != nil {
		s.onDevice(device, method)
	}
}

func (s *Service) methodStarted(method string) {
	s.methodsMu.Lock()
	alreadyStarted := s.methods[method]
	s.methods[method] = true
	s.methodsMu.Unlock()
	if !alreadyStarted {
		log.Printf("event=discovery_method_started method=%s", method)
		if s.events.OnMethodStarted != nil {
			s.events.OnMethodStarted(method)
		}
	}
}

func (s *Service) methodFailed(method string, err error) {
	s.methodsMu.Lock()
	previous, known := s.methods[method]
	s.methods[method] = false
	remaining := false
	for _, healthy := range s.methods {
		remaining = remaining || healthy
	}
	s.methodsMu.Unlock()
	if known && !previous {
		return
	}
	log.Printf("event=discovery_method_failed method=%s error=%s", method, sanitizeLogValue(err.Error()))
	if !remaining && s.events.OnMethodError != nil {
		s.events.OnMethodError(method, err)
	}
}

func (s *Service) hasHealthyMethod() bool {
	s.methodsMu.Lock()
	defer s.methodsMu.Unlock()
	for _, healthy := range s.methods {
		if healthy {
			return true
		}
	}
	return false
}

func (s *Service) claimVerification(endpoint string) bool {
	return s.claimVerificationAt(endpoint, time.Now())
}

func (s *Service) claimVerificationAt(endpoint string, now time.Time) bool {
	s.recentMu.Lock()
	defer s.recentMu.Unlock()
	for key, last := range s.recent {
		if now.Sub(last) >= verificationTTL {
			delete(s.recent, key)
		}
	}
	if _, exists := s.recent[endpoint]; exists {
		return false
	}
	if len(s.recent) >= verificationCacheLimit {
		return false
	}
	s.recent[endpoint] = now
	return true
}

func waitForRetry(ctx context.Context) bool {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func entryToDevice(entry *zeroconf.ServiceEntry) model.Device {
	if entry == nil {
		return model.Device{}
	}
	txt := map[string]string{}
	for _, pair := range entry.Text {
		key, value, ok := strings.Cut(pair, "=")
		if ok {
			txt[key] = value
		}
	}
	ip := ""
	if len(entry.AddrIPv4) > 0 {
		ip = entry.AddrIPv4[0].String()
	} else if len(entry.AddrIPv6) > 0 {
		ip = entry.AddrIPv6[0].String()
	}
	host := txt["host"]
	if host == "" {
		host = strings.TrimSuffix(entry.HostName, ".")
	}
	address := ""
	if parsed := net.ParseIP(ip); parsed != nil {
		address = "https://" + net.JoinHostPort(ip, strconv.Itoa(entry.Port))
	}
	return model.Device{
		ID:          txt["id"],
		OwnerName:   txt["owner"],
		Hostname:    host,
		IP:          ip,
		Address:     address,
		Fingerprint: txt["fp"],
		PublicKey:   txt["pk"],
		Status:      "online",
		Access:      "discovered",
		PrinterIDs:  []string{},
		LastSeen:    time.Now().UTC().Format(time.RFC3339),
	}
}

func sanitizeLogValue(value string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(value))
}
