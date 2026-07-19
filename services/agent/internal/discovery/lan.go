package discovery

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/securetransport"
)

const (
	discoveryMulticastAddress = "239.255.77.78"
	routeProbeAddress         = "192.0.2.1:9"
	announcementLogInterval   = 5 * time.Minute
)

type lanInterface struct {
	iface   net.Interface
	ip      net.IP
	network *net.IPNet
}

type discoveryPacket struct {
	Type            string `json:"type"`
	ProtocolVersion int    `json:"protocolVersion"`
	Device          struct {
		ID          string `json:"id"`
		OwnerName   string `json:"ownerName"`
		Hostname    string `json:"hostname"`
		Fingerprint string `json:"fingerprint"`
		PublicKey   string `json:"publicKey"`
	} `json:"device"`
	Port int `json:"port"`
}

type publicInfo struct {
	Device struct {
		ID          string `json:"id"`
		OwnerName   string `json:"ownerName"`
		Hostname    string `json:"hostname"`
		Fingerprint string `json:"fingerprint"`
		PublicKey   string `json:"publicKey"`
	} `json:"device"`
	ProtocolVersion int `json:"protocolVersion"`
}

type probeError struct {
	kind string
	err  error
}

func (e *probeError) Error() string { return e.err.Error() }
func (e *probeError) Unwrap() error { return e.err }

type scanStats struct {
	mu               sync.Mutex
	attempted        int
	skippedRecent    int
	identityValid    int
	selfFiltered     int
	timeouts         int
	refused          int
	unreachable      int
	resets           int
	httpErrors       int
	invalidIdentity  int
	identityMismatch int
	otherErrors      int
	examples         map[string]string
}

func newScanStats() *scanStats {
	return &scanStats{examples: map[string]string{}}
}

func (s *scanStats) recordSkipped() {
	s.mu.Lock()
	s.skippedRecent++
	s.mu.Unlock()
}

func (s *scanStats) recordAttempt() {
	s.mu.Lock()
	s.attempted++
	s.mu.Unlock()
}

func (s *scanStats) recordSuccess(self bool) {
	s.mu.Lock()
	if self {
		s.selfFiltered++
	} else {
		s.identityValid++
	}
	s.mu.Unlock()
}

func (s *scanStats) recordFailure(ip net.IP, err error) {
	kind := probeFailureKind(err)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch kind {
	case "timeout":
		s.timeouts++
	case "connection_refused":
		s.refused++
	case "unreachable":
		s.unreachable++
	case "connection_reset":
		s.resets++
	case "http_status":
		s.httpErrors++
	case "invalid_identity":
		s.invalidIdentity++
	case "identity_mismatch":
		s.identityMismatch++
	default:
		s.otherErrors++
	}
	if _, exists := s.examples[kind]; !exists {
		s.examples[kind] = ip.String()
	}
}

func (s *scanStats) failureExamples() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.examples))
	for key := range s.examples {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	values := make([]string, 0, len(keys))
	for _, key := range keys {
		values = append(values, key+"="+s.examples[key])
	}
	return strings.Join(values, ",")
}

func probeFailureKind(err error) string {
	var classified *probeError
	if errors.As(err, &classified) {
		return classified.kind
	}
	return classifyTransportFailure(err)
}

func classifyTransportFailure(err error) string {
	if err == nil {
		return "none"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if netError, ok := err.(net.Error); ok && netError.Timeout() {
		return "timeout"
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "connection refused"), strings.Contains(message, "actively refused"):
		return "connection_refused"
	case strings.Contains(message, "no route to host"), strings.Contains(message, "network is unreachable"), strings.Contains(message, "host is unreachable"):
		return "unreachable"
	case strings.Contains(message, "connection reset"):
		return "connection_reset"
	default:
		return "transport"
	}
}

type udpDiscovery struct {
	service *Service
	packet  *ipv4.PacketConn
	group   *net.UDPAddr

	membershipMu sync.Mutex
	joined       map[int]net.Interface
	interfaces   func() ([]lanInterface, error)
	write        func(lanInterface, []byte, *net.UDPAddr) error
	health       announcementHealth
}

func (s *Service) startUDP(interfaces []lanInterface) error {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	return s.startUDPLocked(interfaces)
}

func (s *Service) startUDPLocked(interfaces []lanInterface) error {
	groupIP := net.ParseIP(discoveryMulticastAddress)
	if groupIP == nil {
		return errors.New("invalid discovery multicast address")
	}
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: DiscoveryPort})
	if err != nil {
		return fmt.Errorf("listen on UDP port %d: %w", DiscoveryPort, err)
	}
	packet := ipv4.NewPacketConn(listener)
	group := &net.UDPAddr{IP: groupIP, Port: DiscoveryPort}
	udp := &udpDiscovery{
		service:    s,
		packet:     packet,
		group:      group,
		joined:     make(map[int]net.Interface),
		interfaces: s.refreshNetwork,
		write:      writeMulticast,
	}
	if err := udp.replaceInterfaces(interfaces, false); err != nil {
		_ = packet.Close()
		return err
	}
	if err := packet.SetMulticastLoopback(true); err != nil {
		log.Printf("event=discovery_multicast_option_failed option=loopback error=%s", sanitizeLogValue(err.Error()))
	}
	if err := packet.SetMulticastTTL(1); err != nil {
		log.Printf("event=discovery_multicast_option_failed option=ttl error=%s", sanitizeLogValue(err.Error()))
	}
	s.udp = udp
	s.methodStarted("udp-multicast")
	go udp.readLoop()
	if s.hostingEnabled() {
		go udp.announceLoop()
	}
	return nil
}

func (u *udpDiscovery) replaceInterfaces(interfaces []lanInterface, rejoin bool) error {
	u.membershipMu.Lock()
	defer u.membershipMu.Unlock()
	wanted := make(map[int]lanInterface)
	for _, candidate := range interfaces {
		if _, exists := wanted[candidate.iface.Index]; !exists {
			wanted[candidate.iface.Index] = candidate
		}
	}
	for index, iface := range u.joined {
		if _, keep := wanted[index]; keep && !rejoin {
			continue
		}
		if err := u.packet.LeaveGroup(&iface, u.group); err != nil {
			log.Printf("event=discovery_multicast_leave_failed interface=%s group=%s error=%s", sanitizeLogValue(iface.Name), u.group.String(), sanitizeLogValue(err.Error()))
			if candidate, keep := wanted[index]; keep {
				u.joined[index] = candidate.iface
			}
			continue
		}
		delete(u.joined, index)
	}
	for index, candidate := range wanted {
		if _, exists := u.joined[index]; exists {
			continue
		}
		if err := u.packet.JoinGroup(&candidate.iface, u.group); err != nil {
			log.Printf("event=discovery_multicast_join_failed interface=%s address=%s group=%s error=%s", sanitizeLogValue(candidate.iface.Name), candidate.ip.String(), u.group.String(), sanitizeLogValue(err.Error()))
			continue
		}
		u.joined[index] = candidate.iface
		log.Printf("event=discovery_multicast_joined interface=%s address=%s group=%s", sanitizeLogValue(candidate.iface.Name), candidate.ip.String(), u.group.String())
	}
	if len(u.joined) == 0 {
		return errors.New("no private LAN interface accepted the multicast group")
	}
	return nil
}

func (u *udpDiscovery) announceLoop() {
	u.announce("announce")
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-u.service.ctx.Done():
			return
		case <-ticker.C:
			u.announce("announce")
		}
	}
}

func (u *udpDiscovery) announce(kind string) {
	payload, err := json.Marshal(u.service.packetFor(kind))
	if err != nil {
		u.logAnnouncement("failed", 0, 0, err.Error())
		u.service.methodFailed("udp-multicast", err)
		return
	}
	interfaceSource := u.interfaces
	if interfaceSource == nil {
		interfaceSource = u.service.refreshNetwork
	}
	interfaces, err := interfaceSource()
	if err != nil {
		u.logAnnouncement("failed", 0, 0, err.Error())
		u.service.methodFailed("udp-multicast", err)
		return
	}
	attempted := map[int]bool{}
	sent := map[int]bool{}
	firstError := ""
	for _, candidate := range interfaces {
		if attempted[candidate.iface.Index] {
			continue
		}
		attempted[candidate.iface.Index] = true
		writer := u.write
		if writer == nil {
			writer = writeMulticast
		}
		if err := writer(candidate, payload, u.group); err != nil {
			if firstError == "" {
				firstError = fmt.Sprintf("interface=%s address=%s error=%s", sanitizeLogValue(candidate.iface.Name), candidate.ip.String(), sanitizeLogValue(err.Error()))
			}
			continue
		}
		sent[candidate.iface.Index] = true
	}
	if len(sent) == 0 {
		failure := errors.New("no eligible interface sent a multicast announcement")
		if firstError != "" {
			failure = errors.New(firstError)
		}
		u.logAnnouncement("failed", len(attempted), 0, failure.Error())
		u.service.methodFailed("udp-multicast", failure)
		return
	}
	state := "healthy"
	if len(sent) != len(attempted) {
		state = "partial"
	}
	u.logAnnouncement(state, len(attempted), len(sent), firstError)
	u.service.methodStarted("udp-multicast")
}

type announcementHealth struct {
	mu         sync.Mutex
	state      string
	lastLogged time.Time
	suppressed int
}

func (h *announcementHealth) record(now time.Time, state string) (bool, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	changed := h.state != state
	if changed || h.lastLogged.IsZero() || now.Sub(h.lastLogged) >= announcementLogInterval {
		suppressed := h.suppressed
		h.state = state
		h.lastLogged = now
		h.suppressed = 0
		return true, suppressed
	}
	h.suppressed++
	return false, 0
}

func (u *udpDiscovery) logAnnouncement(state string, attempted, sent int, firstError string) {
	shouldLog, suppressed := u.health.record(time.Now(), state)
	if !shouldLog {
		return
	}
	event := "discovery_announcement_sent"
	if state == "failed" {
		event = "discovery_announcement_failed"
	}
	log.Printf("event=%s status=%s interfaces=%d attempted=%d failed=%d group=%s suppressed=%d error=%s", event, state, sent, attempted, attempted-sent, u.group.String(), suppressed, sanitizeLogValue(firstError))
}

func writeMulticast(candidate lanInterface, payload []byte, group *net.UDPAddr) error {
	// A wildcard-bound receive socket can produce EHOSTUNREACH on macOS even
	// when the route exists. A source-bound sender gives the kernel an explicit
	// LAN interface while the long-lived wildcard socket remains receive-only.
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: candidate.ip, Port: 0})
	if err != nil {
		return fmt.Errorf("bind source address: %w", err)
	}
	packet := ipv4.NewPacketConn(sender)
	defer packet.Close()
	if err := packet.SetMulticastInterface(&candidate.iface); err != nil {
		return fmt.Errorf("set multicast interface: %w", err)
	}
	if err := packet.SetMulticastTTL(1); err != nil {
		return fmt.Errorf("set multicast TTL: %w", err)
	}
	if err := packet.SetMulticastLoopback(true); err != nil {
		return fmt.Errorf("set multicast loopback: %w", err)
	}
	if _, err := packet.WriteTo(payload, nil, group); err != nil {
		return err
	}
	return nil
}

func (u *udpDiscovery) respond(remote *net.UDPAddr) {
	payload, err := json.Marshal(u.service.packetFor("response"))
	if err != nil {
		return
	}
	connection, err := net.DialUDP("udp4", nil, remote)
	if err == nil {
		_, err = connection.Write(payload)
		_ = connection.Close()
	}
	if err != nil {
		log.Printf("event=discovery_response_failed address=%s error=%s", remote.IP.String(), sanitizeLogValue(err.Error()))
	}
}

func (u *udpDiscovery) readLoop() {
	buffer := make([]byte, 4096)
	for {
		n, _, source, err := u.packet.ReadFrom(buffer)
		if err != nil {
			if u.service.ctx.Err() == nil {
				u.service.methodFailed("udp-multicast", err)
			}
			return
		}
		remote, ok := source.(*net.UDPAddr)
		if !ok || !isPrivateLANIP(remote.IP) {
			continue
		}
		announcement, err := parseDiscoveryPacket(buffer[:n])
		if err != nil {
			continue
		}
		if announcement.Device.ID == u.service.self.ID {
			device := deviceFromPacket(announcement, remote.IP)
			u.service.emit(device, "udp-multicast")
			continue
		}
		if announcement.Type == "announce" && u.service.hostingEnabled() {
			u.respond(&net.UDPAddr{IP: remote.IP, Port: DiscoveryPort})
		}
		u.service.scheduleVerification(remote.IP, announcement.Port, &announcement, "udp-multicast")
	}
}

func (s *Service) packetFor(kind string) discoveryPacket {
	packet := discoveryPacket{Type: kind, ProtocolVersion: ProtocolVersion, Port: s.lanPort}
	packet.Device.ID = s.self.ID
	packet.Device.OwnerName = s.self.OwnerName
	packet.Device.Hostname = s.self.Hostname
	packet.Device.Fingerprint = s.self.Fingerprint
	packet.Device.PublicKey = s.self.PublicKey
	return packet
}

func parseDiscoveryPacket(payload []byte) (discoveryPacket, error) {
	var packet discoveryPacket
	if len(payload) == 0 || len(payload) > 4096 || json.Unmarshal(payload, &packet) != nil {
		return packet, errors.New("invalid discovery packet")
	}
	if (packet.Type != "announce" && packet.Type != "response") || packet.ProtocolVersion != ProtocolVersion || packet.Port < 1 || packet.Port > 65535 {
		return packet, errors.New("unsupported discovery packet")
	}
	if !validIdentity(packet.Device.ID, packet.Device.OwnerName, packet.Device.Hostname, packet.Device.Fingerprint) || !identity.ValidPublicKey(packet.Device.PublicKey) || identity.Fingerprint(packet.Device.PublicKey) != packet.Device.Fingerprint {
		return packet, errors.New("invalid discovery identity")
	}
	return packet, nil
}

func deviceFromPacket(packet discoveryPacket, ip net.IP) model.Device {
	return model.Device{
		ID: packet.Device.ID, OwnerName: packet.Device.OwnerName, Hostname: packet.Device.Hostname,
		IP: ip.String(), Address: "https://" + net.JoinHostPort(ip.String(), strconv.Itoa(packet.Port)), Fingerprint: packet.Device.Fingerprint, PublicKey: packet.Device.PublicKey,
		Status: "online", Access: "discovered", PrinterIDs: []string{}, LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
}

func (s *Service) scheduleVerification(ip net.IP, port int, expected *discoveryPacket, method string) bool {
	select {
	case s.verifySlots <- struct{}{}:
	case <-s.ctx.Done():
		return false
	default:
		return false
	}
	endpoint := net.JoinHostPort(ip.String(), strconv.Itoa(port))
	if !s.claimVerification(endpoint) {
		<-s.verifySlots
		return false
	}
	go s.verify(ip, port, expected, method)
	return true
}

func (s *Service) verify(ip net.IP, port int, expected *discoveryPacket, method string) {
	defer func() { <-s.verifySlots }()
	ctx, cancel := context.WithTimeout(s.ctx, 900*time.Millisecond)
	defer cancel()
	device, err := s.fetchDevice(ctx, ip, port, expected)
	if err != nil || device.ID == s.self.ID {
		return
	}
	s.emit(device, method)
}

func (s *Service) fetchDevice(ctx context.Context, ip net.IP, port int, expected *discoveryPacket) (model.Device, error) {
	if !isPrivateLANIP(ip) || port < 1 || port > 65535 {
		return model.Device{}, &probeError{kind: "unsafe_endpoint", err: errors.New("unsafe discovery endpoint")}
	}
	address := "https://" + net.JoinHostPort(ip.String(), strconv.Itoa(port))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/v1/public/info", nil)
	if err != nil {
		return model.Device{}, &probeError{kind: "request", err: err}
	}
	client := s.httpClient
	ownedClient := false
	if client == nil {
		expectedPublicKey, expectedFingerprint := "", ""
		if expected != nil {
			expectedPublicKey = expected.Device.PublicKey
			expectedFingerprint = expected.Device.Fingerprint
		}
		client = securetransport.Client(expectedPublicKey, expectedFingerprint, 900*time.Millisecond)
		ownedClient = true
	}
	if ownedClient {
		defer client.CloseIdleConnections()
	}
	response, err := client.Do(request)
	if err != nil {
		return model.Device{}, &probeError{kind: classifyTransportFailure(err), err: err}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return model.Device{}, &probeError{kind: "http_status", err: fmt.Errorf("identity probe returned HTTP %d", response.StatusCode)}
	}
	var info publicInfo
	decoder := json.NewDecoder(io.LimitReader(response.Body, 1<<20))
	if err := decoder.Decode(&info); err != nil || info.ProtocolVersion != ProtocolVersion || !validIdentity(info.Device.ID, info.Device.OwnerName, info.Device.Hostname, info.Device.Fingerprint) || !identity.ValidPublicKey(info.Device.PublicKey) || identity.Fingerprint(info.Device.PublicKey) != info.Device.Fingerprint {
		return model.Device{}, &probeError{kind: "invalid_identity", err: errors.New("identity probe returned an invalid RelayPrint identity")}
	}
	if s.httpClient == nil {
		if err := securetransport.ValidateResponseIdentity(response, info.Device.PublicKey, info.Device.Fingerprint); err != nil {
			return model.Device{}, &probeError{kind: "identity_mismatch", err: err}
		}
	}
	if expected != nil && (info.Device.ID != expected.Device.ID || info.Device.Fingerprint != expected.Device.Fingerprint) {
		return model.Device{}, &probeError{kind: "identity_mismatch", err: errors.New("discovery identity did not match the probed endpoint")}
	}
	return model.Device{
		ID: info.Device.ID, OwnerName: info.Device.OwnerName, Hostname: info.Device.Hostname,
		IP: ip.String(), Address: address, Fingerprint: info.Device.Fingerprint, PublicKey: info.Device.PublicKey,
		Status: "online", Access: "discovered", PrinterIDs: []string{}, LastSeen: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func discoveryHTTPClient() *http.Client {
	return securetransport.Client("", "", 900*time.Millisecond)
}

func validIdentity(id, owner, hostname, fingerprint string) bool {
	return strings.TrimSpace(id) != "" && len(id) <= 128 && strings.TrimSpace(owner) != "" && len(owner) <= 80 && strings.TrimSpace(hostname) != "" && len(hostname) <= 255 && strings.TrimSpace(fingerprint) != "" && len(fingerprint) <= 256
}

func isPrivateLANIP(ip net.IP) bool {
	return ip != nil && ip.To4() != nil && !ip.IsLoopback() && !ip.IsUnspecified() && !ip.IsMulticast() && (ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

func (s *Service) currentLANInterfaces() ([]lanInterface, error) {
	provider := s.listInterfaces
	if provider == nil {
		provider = listLANInterfaces
	}
	return provider()
}

func lanInterfacesSignature(interfaces []lanInterface) string {
	values := make([]string, 0, len(interfaces))
	for _, candidate := range interfaces {
		network := ""
		if candidate.network != nil {
			network = candidate.network.String()
		}
		values = append(values, fmt.Sprintf("%d/%s/%s", candidate.iface.Index, candidate.ip.String(), network))
	}
	sort.Strings(values)
	return strings.Join(values, ",")
}

func (s *Service) refreshNetwork() ([]lanInterface, error) {
	interfaces, err := s.currentLANInterfaces()
	if err != nil {
		return nil, err
	}
	signature := lanInterfacesSignature(interfaces)
	s.networkMu.Lock()
	if s.closed || (s.ctx != nil && s.ctx.Err() != nil) {
		s.networkMu.Unlock()
		return nil, context.Canceled
	}
	previous := s.networkSignature
	changed := signature != previous
	if changed {
		s.networkSignature = signature
	}
	var udpErr error
	if s.udp == nil {
		udpErr = s.startUDPLocked(interfaces)
	} else {
		udpErr = s.udp.replaceInterfaces(interfaces, changed)
	}
	var mdnsErr error
	if changed {
		mdnsErr = s.restartMDNSLocked()
	}
	s.networkMu.Unlock()
	if changed {
		log.Printf("event=discovery_network_changed previous=%s current=%s", sanitizeLogValue(previous), sanitizeLogValue(signature))
	}
	if udpErr != nil {
		s.methodFailed("udp-multicast", udpErr)
		log.Printf("event=discovery_method_unavailable method=udp-multicast error=%s", sanitizeLogValue(udpErr.Error()))
	}
	if mdnsErr != nil {
		log.Printf("event=discovery_method_unavailable method=mdns error=%s", sanitizeLogValue(mdnsErr.Error()))
	}
	return interfaces, nil
}

func listLANInterfaces() ([]lanInterface, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	result := make([]lanInterface, 0)
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagMulticast == 0 || iface.Flags&net.FlagPointToPoint != 0 || likelyVirtualInterface(iface.Name) {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			ip, network, err := net.ParseCIDR(address.String())
			if err == nil && isPrivateLANIP(ip) {
				result = append(result, lanInterface{iface: iface, ip: append(net.IP(nil), ip.To4()...), network: network})
			}
		}
	}
	if len(result) == 0 {
		return nil, errors.New("no active private IPv4 LAN interface")
	}
	return result, nil
}

func preferredScanInterfaces(interfaces []lanInterface) ([]lanInterface, string) {
	preferredIP, err := defaultRouteIPv4()
	if err != nil {
		return interfaces, "default-route-unavailable"
	}
	selected := selectScanInterfaces(interfaces, preferredIP)
	if len(selected) == 0 {
		return interfaces, "default-route-not-eligible"
	}
	return selected, "default-route"
}

func defaultRouteIPv4() (net.IP, error) {
	remote, err := net.ResolveUDPAddr("udp4", routeProbeAddress)
	if err != nil {
		return nil, err
	}
	connection, err := net.DialUDP("udp4", nil, remote)
	if err != nil {
		return nil, err
	}
	defer connection.Close()
	local, ok := connection.LocalAddr().(*net.UDPAddr)
	if !ok || local.IP.To4() == nil {
		return nil, errors.New("default route did not select an IPv4 address")
	}
	return append(net.IP(nil), local.IP.To4()...), nil
}

func selectScanInterfaces(interfaces []lanInterface, preferredIP net.IP) []lanInterface {
	preferred := preferredIP.To4()
	if preferred == nil {
		return nil
	}
	for _, candidate := range interfaces {
		if candidate.ip.Equal(preferred) {
			return []lanInterface{candidate}
		}
	}
	return nil
}

func formatLANInterfaces(interfaces []lanInterface) string {
	values := make([]string, 0, len(interfaces))
	for _, candidate := range interfaces {
		values = append(values, sanitizeLogValue(candidate.iface.Name)+"/"+candidate.ip.String())
	}
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, ",")
}

func likelyVirtualInterface(name string) bool {
	value := strings.ToLower(name)
	for _, marker := range []string{"awdl", "llw", "utun", "docker", "veth", "vmnet", "vethernet", "virtualbox"} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return strings.HasPrefix(value, "bridge")
}

func scanCandidates(interfaces []lanInterface, limit int) []net.IP {
	seen := map[string]bool{}
	local := map[string]bool{}
	for _, candidate := range interfaces {
		local[candidate.ip.String()] = true
	}
	result := make([]net.IP, 0)
	for _, candidate := range interfaces {
		for _, ip := range boundedSubnetHosts(candidate.ip, candidate.network.Mask) {
			key := ip.String()
			if local[key] || seen[key] {
				continue
			}
			seen[key] = true
			result = append(result, ip)
			if len(result) >= limit {
				return result
			}
		}
	}
	return result
}

func boundedSubnetHosts(localIP net.IP, originalMask net.IPMask) []net.IP {
	ip := localIP.To4()
	if ip == nil {
		return nil
	}
	ones, bits := originalMask.Size()
	if bits != 32 || ones <= 0 {
		return nil
	}
	if ones < 24 {
		ones = 24
	}
	mask := net.CIDRMask(ones, 32)
	networkValue := binary.BigEndian.Uint32(ip) & binary.BigEndian.Uint32(mask)
	broadcastValue := networkValue | ^binary.BigEndian.Uint32(mask)
	result := make([]net.IP, 0, 254)
	for value := networkValue + 1; value < broadcastValue && len(result) < 254; value++ {
		candidate := make(net.IP, net.IPv4len)
		binary.BigEndian.PutUint32(candidate, value)
		result = append(result, candidate)
	}
	return result
}

func (s *Service) scanLoop() {
	initial := time.NewTimer(2500 * time.Millisecond)
	defer initial.Stop()
	initialTick := initial.C
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-initialTick:
			s.scanCurrentSubnet()
			initialTick = nil
		case <-ticker.C:
			s.scanCurrentSubnet()
		case <-s.scanNow:
			s.scanCurrentSubnet()
		}
	}
}

func (s *Service) scanCurrentSubnet() {
	interfaces, err := s.refreshNetwork()
	if err != nil {
		s.methodFailed("subnet-scan", err)
		return
	}
	scanInterfaces, candidates, selectionReason := s.buildScanPlan(interfaces)
	planSignature := selectionReason + "|" + lanInterfacesSignature(interfaces) + "|" + lanInterfacesSignature(scanInterfaces)
	s.scanPlanMu.Lock()
	planChanged := s.scanPlanSignature != planSignature
	if planChanged {
		s.scanPlanSignature = planSignature
	}
	s.scanPlanMu.Unlock()
	if planChanged {
		log.Printf("event=discovery_scan_interfaces reason=%s eligible=%s selected=%s", selectionReason, formatLANInterfaces(interfaces), formatLANInterfaces(scanInterfaces))
	}
	if len(candidates) == 0 {
		s.methodFailed("subnet-scan", errors.New("no eligible private subnet scan candidates"))
		return
	}
	s.methodStarted("subnet-scan")
	s.scanSubnet(candidates)
}

func (s *Service) buildScanPlan(interfaces []lanInterface) ([]lanInterface, []net.IP, string) {
	selector := s.selectScanInterfaces
	if selector == nil {
		selector = preferredScanInterfaces
	}
	scanInterfaces, selectionReason := selector(interfaces)
	return scanInterfaces, scanCandidates(scanInterfaces, 254), selectionReason
}

func (s *Service) scanSubnet(candidates []net.IP) {
	started := time.Now()
	log.Printf("event=discovery_scan_started candidates=%d port=%d", len(candidates), DefaultLANPort)
	jobs := make(chan net.IP)
	stats := newScanStats()
	var workers sync.WaitGroup
	workerCount := 64
	if len(candidates) < workerCount {
		workerCount = len(candidates)
	}
	for range workerCount {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for ip := range jobs {
				endpoint := net.JoinHostPort(ip.String(), strconv.Itoa(DefaultLANPort))
				if !s.claimVerification(endpoint) {
					stats.recordSkipped()
					continue
				}
				stats.recordAttempt()
				probeCtx, cancel := context.WithTimeout(s.ctx, 750*time.Millisecond)
				device, err := s.fetchDevice(probeCtx, ip, DefaultLANPort, nil)
				cancel()
				if err != nil {
					stats.recordFailure(ip, err)
					continue
				}
				self := device.ID == s.self.ID
				stats.recordSuccess(self)
				if !self {
					s.emit(device, "subnet-scan")
				}
			}
		}()
	}
	for _, ip := range candidates {
		select {
		case jobs <- ip:
		case <-s.ctx.Done():
			close(jobs)
			workers.Wait()
			return
		}
	}
	close(jobs)
	workers.Wait()
	log.Printf("event=discovery_scan_completed candidates=%d attempted=%d skipped_recent=%d found=%d self_filtered=%d timeouts=%d refused=%d unreachable=%d resets=%d http_errors=%d invalid_identity=%d identity_mismatch=%d other_errors=%d duration_ms=%d", len(candidates), stats.attempted, stats.skippedRecent, stats.identityValid, stats.selfFiltered, stats.timeouts, stats.refused, stats.unreachable, stats.resets, stats.httpErrors, stats.invalidIdentity, stats.identityMismatch, stats.otherErrors, time.Since(started).Milliseconds())
	if examples := stats.failureExamples(); examples != "" {
		log.Printf("event=discovery_scan_failure_examples examples=%s", examples)
	}
}
