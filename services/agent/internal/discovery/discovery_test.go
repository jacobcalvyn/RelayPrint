package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/grandcat/zeroconf"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func TestEntryToDeviceHandlesNilEntry(t *testing.T) {
	if device := entryToDevice(nil); device.ID != "" {
		t.Fatalf("nil discovery entry produced a device: %#v", device)
	}
}

func TestEntryToDeviceUsesPrivateIPv4Address(t *testing.T) {
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := identity.Fingerprint(publicKey)
	entry := zeroconf.NewServiceEntry("Office", ServiceType, "local.")
	entry.Port = 53843
	entry.Text = []string{"id=dev_office", "owner=Office", "host=OFFICE-PC", "fp=" + fingerprint, "pk=" + publicKey, "v=3"}
	entry.AddrIPv4 = append(entry.AddrIPv4, []byte{192, 168, 1, 44})
	device := entryToDevice(entry)
	if device.ID != "dev_office" || device.Address != "https://192.168.1.44:53843" || device.PublicKey != publicKey {
		t.Fatalf("unexpected discovery device: %#v", device)
	}
}

func TestDiscoveryPacketRequiresCompatibleIdentity(t *testing.T) {
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{self: model.SelfDevice{ID: "self", OwnerName: "Owner", Hostname: "HOST", Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey}, lanPort: DefaultLANPort}
	payload, err := json.Marshal(service.packetFor("announce"))
	if err != nil {
		t.Fatal(err)
	}
	packet, err := parseDiscoveryPacket(payload)
	if err != nil || packet.Device.ID != "self" || packet.Port != DefaultLANPort {
		t.Fatalf("valid announcement was rejected: packet=%#v err=%v", packet, err)
	}
	packet.ProtocolVersion = ProtocolVersion + 1
	payload, _ = json.Marshal(packet)
	if _, err := parseDiscoveryPacket(payload); err == nil {
		t.Fatal("incompatible discovery packet was accepted")
	}
}

func TestClientOnlyDiscoveryDoesNotAdvertiseHosting(t *testing.T) {
	if (&Service{lanPort: 0}).hostingEnabled() {
		t.Fatal("client-only discovery advertised a host endpoint")
	}
	if !(&Service{lanPort: DefaultLANPort}).hostingEnabled() {
		t.Fatal("bound LAN discovery did not advertise its host endpoint")
	}
}

func TestBoundedSubnetHostsNeverScansMoreThanOneSlash24(t *testing.T) {
	hosts := boundedSubnetHosts(net.ParseIP("10.42.7.19"), net.CIDRMask(16, 32))
	if len(hosts) != 254 || hosts[0].String() != "10.42.7.1" || hosts[len(hosts)-1].String() != "10.42.7.254" {
		t.Fatalf("unexpected bounded scan range: count=%d first=%v last=%v", len(hosts), hosts[0], hosts[len(hosts)-1])
	}
}

func TestDiscoveryMulticastAddressUsesAdministrativelyScopedLocalRange(t *testing.T) {
	group := net.ParseIP(discoveryMulticastAddress)
	_, localScope, err := net.ParseCIDR("239.255.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	if group == nil || !localScope.Contains(group) {
		t.Fatalf("discovery group is outside IPv4 local scope: %q", discoveryMulticastAddress)
	}
}

func TestSelectScanInterfacesUsesDefaultRouteAddressOnly(t *testing.T) {
	interfaces := []lanInterface{
		{iface: net.Interface{Index: 4, Name: "Wi-Fi"}, ip: net.ParseIP("10.20.30.40"), network: &net.IPNet{IP: net.ParseIP("10.20.30.0"), Mask: net.CIDRMask(24, 32)}},
		{iface: net.Interface{Index: 8, Name: "Local Area Connection"}, ip: net.ParseIP("192.168.137.1"), network: &net.IPNet{IP: net.ParseIP("192.168.137.0"), Mask: net.CIDRMask(24, 32)}},
	}
	selected := selectScanInterfaces(interfaces, net.ParseIP("10.20.30.40"))
	if len(selected) != 1 || selected[0].ip.String() != "10.20.30.40" {
		t.Fatalf("default-route selection kept unrelated subnets: %#v", selected)
	}
	if candidates := scanCandidates(selected, 254); len(candidates) != 253 {
		t.Fatalf("default-route scan generated %d candidates", len(candidates))
	}
}

func TestScanPlanUsesCurrentInterfaceAfterAddressChange(t *testing.T) {
	current := []lanInterface{testLANInterface(t, 4, "Wi-Fi", "192.168.1.139/24")}
	service := &Service{
		listInterfaces: func() ([]lanInterface, error) { return current, nil },
		selectScanInterfaces: func(interfaces []lanInterface) ([]lanInterface, string) {
			return interfaces, "test"
		},
	}
	interfaces, err := service.currentLANInterfaces()
	if err != nil {
		t.Fatal(err)
	}
	_, firstCandidates, _ := service.buildScanPlan(interfaces)
	current = []lanInterface{testLANInterface(t, 4, "Wi-Fi", "192.168.110.9/24")}
	interfaces, err = service.currentLANInterfaces()
	if err != nil {
		t.Fatal(err)
	}
	_, secondCandidates, _ := service.buildScanPlan(interfaces)
	if len(firstCandidates) != 253 || firstCandidates[0].String() != "192.168.1.1" {
		t.Fatalf("unexpected first scan plan: count=%d first=%v", len(firstCandidates), firstCandidates[0])
	}
	if len(secondCandidates) != 253 || secondCandidates[0].String() != "192.168.110.1" {
		t.Fatalf("scan plan kept the stale subnet: count=%d first=%v", len(secondCandidates), secondCandidates[0])
	}
}

func TestAnnouncementUsesCurrentSourceAddress(t *testing.T) {
	current := []lanInterface{testLANInterface(t, 4, "Wi-Fi", "192.168.1.139/24")}
	sources := []string{}
	service := &Service{methods: map[string]bool{}, self: model.SelfDevice{ID: "self"}, lanPort: DefaultLANPort}
	udp := &udpDiscovery{
		service: service,
		group:   &net.UDPAddr{IP: net.ParseIP(discoveryMulticastAddress), Port: DiscoveryPort},
		interfaces: func() ([]lanInterface, error) {
			return current, nil
		},
		write: func(candidate lanInterface, _ []byte, _ *net.UDPAddr) error {
			sources = append(sources, candidate.ip.String())
			return nil
		},
	}
	udp.announce("announce")
	current = []lanInterface{testLANInterface(t, 4, "Wi-Fi", "192.168.110.9/24")}
	udp.announce("announce")
	if len(sources) != 2 || sources[0] != "192.168.1.139" || sources[1] != "192.168.110.9" {
		t.Fatalf("announcement retained a stale source address: %#v", sources)
	}
}

func TestAnnouncementLoggingIsRateLimitedAndReportsTransitions(t *testing.T) {
	now := time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC)
	health := &announcementHealth{}
	if logNow, _ := health.record(now, "healthy"); !logNow {
		t.Fatal("initial announcement state was not logged")
	}
	if logNow, _ := health.record(now.Add(time.Second), "healthy"); logNow {
		t.Fatal("repeated healthy announcement was not suppressed")
	}
	if logNow, suppressed := health.record(now.Add(announcementLogInterval), "healthy"); !logNow || suppressed != 1 {
		t.Fatalf("periodic summary did not report suppressed events: log=%t suppressed=%d", logNow, suppressed)
	}
	if logNow, _ := health.record(now.Add(announcementLogInterval+time.Second), "failed"); !logNow {
		t.Fatal("announcement failure transition was suppressed")
	}
}

func TestDiscoveryMethodFailureReportsAggregateOutageOnce(t *testing.T) {
	failures := 0
	service := &Service{
		methods: map[string]bool{"mdns": false, "subnet-scan": false, "udp-multicast": true},
		events: Events{OnMethodError: func(string, error) {
			failures++
		}},
	}
	service.methodFailed("udp-multicast", errors.New("source address unavailable"))
	service.methodFailed("udp-multicast", errors.New("source address unavailable"))
	if failures != 1 {
		t.Fatalf("aggregate discovery outage was reported %d times", failures)
	}
	service.methodStarted("udp-multicast")
	if !service.hasHealthyMethod() {
		t.Fatal("successful announcement did not recover discovery health")
	}
}

func TestProbeFailureClassification(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{err: context.DeadlineExceeded, want: "timeout"},
		{err: errors.New("dial tcp: connect: connection refused"), want: "connection_refused"},
		{err: errors.New("No connection could be made because the target machine actively refused it"), want: "connection_refused"},
		{err: errors.New("dial tcp: no route to host"), want: "unreachable"},
		{err: &probeError{kind: "invalid_identity", err: errors.New("invalid")}, want: "invalid_identity"},
	}
	for _, test := range tests {
		if got := probeFailureKind(test.err); got != test.want {
			t.Fatalf("classified %q as %q, want %q", test.err, got, test.want)
		}
	}
}

func TestFetchDeviceVerifiesAnnouncedIdentity(t *testing.T) {
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := identity.Fingerprint(publicKey)
	service := &Service{
		self: model.SelfDevice{ID: "self"},
		httpClient: &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			body := `{"device":{"id":"peer-1","ownerName":"Office","hostname":"OFFICE-PC","fingerprint":"` + fingerprint + `","publicKey":"` + publicKey + `"},"protocolVersion":3}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: request}, nil
		})},
	}
	expected := discoveryPacket{Type: "announce", ProtocolVersion: ProtocolVersion, Port: DefaultLANPort}
	expected.Device.ID = "peer-1"
	expected.Device.OwnerName = "Office"
	expected.Device.Hostname = "OFFICE-PC"
	expected.Device.Fingerprint = fingerprint
	expected.Device.PublicKey = publicKey
	device, err := service.fetchDevice(context.Background(), net.ParseIP("192.168.1.44"), DefaultLANPort, &expected)
	if err != nil || device.ID != "peer-1" || device.Address != "https://192.168.1.44:53843" {
		t.Fatalf("verified endpoint was rejected: device=%#v err=%v", device, err)
	}
	expected.Device.Fingerprint = "different"
	if _, err := service.fetchDevice(context.Background(), net.ParseIP("192.168.1.44"), DefaultLANPort, &expected); err == nil {
		t.Fatal("mismatched announced identity was accepted")
	}
}

func TestScanNowClearsDefaultPortVerificationCache(t *testing.T) {
	service := &Service{
		recent: map[string]time.Time{
			"192.168.1.20:53843": time.Now(),
			"192.168.1.21:61219": time.Now(),
		},
		scanNow: make(chan struct{}, 1),
	}

	service.ScanNow()
	if _, exists := service.recent["192.168.1.20:53843"]; exists {
		t.Fatal("manual scan kept the default-port verification cache")
	}
	if _, exists := service.recent["192.168.1.21:61219"]; !exists {
		t.Fatal("manual scan cleared an unrelated advertised port")
	}
	if len(service.scanNow) != 1 {
		t.Fatal("manual scan did not queue a subnet scan")
	}
}

func TestVerificationCacheHasHardCapacity(t *testing.T) {
	service := &Service{recent: make(map[string]time.Time)}
	firstEndpoint := "192.168.1.20:10000"
	for index := 0; index < verificationCacheLimit; index++ {
		endpoint := net.JoinHostPort("192.168.1.20", strconv.Itoa(10000+index))
		if !service.claimVerification(endpoint) {
			t.Fatalf("new endpoint %q was unexpectedly skipped", endpoint)
		}
	}
	for index := 0; index < 100; index++ {
		endpoint := net.JoinHostPort("192.168.1.21", strconv.Itoa(20000+index))
		if service.claimVerification(endpoint) {
			t.Fatalf("cache pressure evicted a live cooldown for %q", endpoint)
		}
	}
	if len(service.recent) != verificationCacheLimit {
		t.Fatalf("verification cache grew to %d entries", len(service.recent))
	}
	if _, exists := service.recent[firstEndpoint]; !exists || service.claimVerification(firstEndpoint) {
		t.Fatal("cache pressure removed the first live cooldown")
	}
}

func TestVerificationCacheReclaimsExpiredEntries(t *testing.T) {
	now := time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)
	service := &Service{recent: map[string]time.Time{
		"192.168.1.20:53843": now.Add(-verificationTTL),
	}}
	if !service.claimVerificationAt("192.168.1.21:53843", now) {
		t.Fatal("expired cooldown prevented a new verification")
	}
	if _, exists := service.recent["192.168.1.20:53843"]; exists {
		t.Fatal("expired cooldown was not reclaimed")
	}
}

func TestVerificationSchedulerDoesNotQueueWhenWorkersAreFull(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service := &Service{
		ctx:         ctx,
		recent:      make(map[string]time.Time),
		verifySlots: make(chan struct{}, 1),
	}
	service.verifySlots <- struct{}{}
	if service.scheduleVerification(net.ParseIP("192.168.1.44"), DefaultLANPort, nil, "test") {
		t.Fatal("verification was scheduled after the worker limit was reached")
	}
	if len(service.recent) != 0 {
		t.Fatal("dropped verification polluted the recent endpoint cache")
	}
}

func testLANInterface(t *testing.T, index int, name, cidr string) lanInterface {
	t.Helper()
	ip, network, err := net.ParseCIDR(cidr)
	if err != nil {
		t.Fatal(err)
	}
	return lanInterface{iface: net.Interface{Index: index, Name: name}, ip: ip.To4(), network: network}
}
