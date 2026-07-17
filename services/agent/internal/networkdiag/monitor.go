package networkdiag

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"

	"relayprint/services/agent/internal/model"
)

const multicastProbeAddress = "239.255.77.77"
const peerEvidenceTTL = 3 * time.Minute

type Monitor struct {
	mu                 sync.RWMutex
	status             model.NetworkStatus
	permissionDeclared bool
	loopbackOnly       bool
	listenerFailure    string
	lastOutboundPeer   time.Time
	lastInboundPeer    time.Time
}

func New(lanPort int, serviceType string, permissionDeclared bool) *Monitor {
	return &Monitor{
		permissionDeclared: permissionDeclared,
		status: model.NetworkStatus{
			Access:          "checking",
			HostAccess:      "checking",
			ClientAccess:    "checking",
			Permission:      "checking",
			Discovery:       "starting",
			Listener:        "checking",
			Firewall:        "unknown",
			NetworkProfile:  "unknown",
			Message:         "Checking local network access.",
			ServiceType:     serviceType,
			LANPort:         lanPort,
			Addresses:       []string{},
			SettingsAction:  true,
			PermissionBasis: "runtime-probe",
		},
	}
}

// NewLoopback returns a static monitor for development agents that must never
// expose a listener or discovery traffic beyond the local computer.
func NewLoopback(serviceType string) *Monitor {
	now := time.Now().UTC().Format(time.RFC3339)
	return &Monitor{
		loopbackOnly: true,
		status: model.NetworkStatus{
			Access:          "available",
			HostAccess:      "blocked",
			ClientAccess:    "unavailable",
			Permission:      "available",
			Discovery:       "unavailable",
			Listener:        "bound",
			Firewall:        "not_applicable",
			NetworkProfile:  "Loopback only",
			Message:         "Development mode is limited to this computer.",
			ServiceType:     serviceType,
			LANPort:         0,
			Addresses:       []string{"127.0.0.1"},
			LastCheckedAt:   now,
			SettingsAction:  false,
			PermissionBasis: "loopback-only",
		},
	}
}

func (m *Monitor) Snapshot() model.NetworkStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	status := m.status
	status.Addresses = append([]string(nil), m.status.Addresses...)
	return status
}

func (m *Monitor) Check(ctx context.Context) {
	if m.loopbackOnly {
		return
	}
	addresses, interfaces, addressErr := localLANInterfaces()
	probeErr := error(nil)
	if addressErr == nil {
		probeErr = multicastSelfProbe(ctx, interfaces)
	}
	platform := inspectPlatform(ctx, m.status.LANPort)

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listenerFailure != "" {
		platform.listener = "missing"
		if platform.detail != "" {
			platform.detail += "; "
		}
		platform.detail += "LAN listener failed: " + m.listenerFailure
	}
	m.status.Addresses = addresses
	m.status.Firewall = effectiveFirewallStatus(platform.firewall, platform.profile)
	m.status.Listener = platform.listener
	m.status.NetworkProfile = platform.profile
	m.status.LastCheckedAt = time.Now().UTC().Format(time.RFC3339)
	m.status.SettingsAction = platform.settingsAction
	now := time.Now()
	outboundConfirmed := recentPeerEvidence(m.lastOutboundPeer, now)
	inboundConfirmed := recentPeerEvidence(m.lastInboundPeer, now)

	switch {
	case addressErr != nil:
		m.status.Access = "needs_attention"
		m.status.HostAccess = "blocked"
		m.status.ClientAccess = "unavailable"
		m.status.Permission = "unknown"
		m.status.PermissionBasis = "runtime-probe"
		m.status.Message = addressErr.Error()
	case !m.permissionDeclared && platform.requiresDeclaration:
		m.status.Access = "needs_attention"
		m.status.HostAccess = "blocked"
		m.status.ClientAccess = "unavailable"
		m.status.Permission = "missing"
		m.status.PermissionBasis = "bundle-declaration"
		m.status.Message = "Local network permission is not declared by this app build."
	case platform.listener == "missing":
		m.status.Access = "needs_attention"
		m.status.HostAccess = "blocked"
		m.status.ClientAccess = "available"
		m.setPermissionEvidence(probeErr, outboundConfirmed)
		if m.listenerFailure != "" {
			m.status.Message = fmt.Sprintf("RelayPrint cannot share printers because LAN port %d is unavailable. Close the conflicting app, then restart RelayPrint.", m.status.LANPort)
		} else {
			m.status.Message = "RelayPrint is running, but its LAN TCP listener is not reachable from the expected agent process."
		}
	case platform.listener == "unknown" || (platform.firewall == "unknown" && platform.settingsAction):
		m.status.Access = "needs_attention"
		m.status.HostAccess = "unknown"
		m.status.ClientAccess = "available"
		m.setPermissionEvidence(probeErr, outboundConfirmed)
		m.status.Message = "RelayPrint could not verify the Windows LAN listener or firewall state. Review the diagnostic log and Windows network settings."
	case platform.firewall == "missing":
		m.status.Access = "needs_attention"
		m.status.HostAccess = "blocked"
		m.status.ClientAccess = "available"
		m.setPermissionEvidence(probeErr, outboundConfirmed)
		m.status.Message = "RelayPrint is not allowed through Windows Firewall on the active network profile. Reinstall or repair RelayPrint to recreate its local-subnet rules."
	case probeErr != nil && outboundConfirmed:
		m.status.Access = "available"
		if inboundConfirmed {
			m.status.HostAccess = "available"
		} else {
			m.status.HostAccess = "configured"
		}
		m.status.ClientAccess = "available"
		m.status.Permission = "available"
		m.status.PermissionBasis = "outbound-peer-connectivity"
		m.status.Message = "Outbound peer connectivity is confirmed. Multicast is unavailable, so fallback discovery remains active."
	case probeErr != nil && inboundConfirmed:
		m.status.Access = "needs_attention"
		m.status.HostAccess = "available"
		m.status.ClientAccess = "degraded"
		m.status.Permission = "needs_attention"
		m.status.PermissionBasis = "inbound-only"
		m.status.Message = "Other computers can reach this host, but outbound local-network access is blocked. Enable RelayPrint in macOS Local Network settings."
	case probeErr != nil:
		m.status.Access = "needs_attention"
		m.status.HostAccess = "unknown"
		m.status.ClientAccess = "degraded"
		m.status.Permission = "needs_attention"
		m.status.PermissionBasis = "multicast-self-test"
		if platform.requiresDeclaration {
			m.status.Message = "macOS blocked RelayPrint's Local Network access. Enable RelayPrint in Privacy & Security, or use Reset access if it is already enabled."
		} else {
			m.status.Message = "The multicast access check failed. Allow local network access and check the Wi-Fi configuration."
		}
	default:
		m.status.Access = "available"
		if inboundConfirmed {
			m.status.HostAccess = "available"
		} else {
			m.status.HostAccess = "configured"
		}
		m.status.ClientAccess = "available"
		m.status.Permission = "available"
		m.status.PermissionBasis = "multicast-self-test"
		m.status.Message = "The LAN listener and multicast self-check are available. Waiting for a peer confirms end-to-end discovery."
	}
	probeDetail := "none"
	if probeErr != nil {
		probeDetail = sanitizeLogValue(probeErr.Error())
	}
	log.Printf("event=network_check access=%s host_access=%s client_access=%s permission=%s discovery=%s listener=%s firewall=%s profile=%s addresses=%s probe_error=%s detail=%s", m.status.Access, m.status.HostAccess, m.status.ClientAccess, m.status.Permission, m.status.Discovery, m.status.Listener, m.status.Firewall, sanitizeLogValue(m.status.NetworkProfile), strings.Join(m.status.Addresses, ","), probeDetail, sanitizeLogValue(platform.detail))
}

// MarkListenerUnavailable records a host-only failure without disabling the
// outbound discovery and client paths.
func (m *Monitor) MarkListenerUnavailable(err error) {
	if err == nil || m.loopbackOnly {
		return
	}
	m.mu.Lock()
	m.listenerFailure = err.Error()
	m.status.Access = "needs_attention"
	m.status.HostAccess = "blocked"
	m.status.ClientAccess = "available"
	m.status.Listener = "missing"
	m.status.Message = fmt.Sprintf("RelayPrint cannot share printers because LAN port %d is unavailable. Close the conflicting app, then restart RelayPrint.", m.status.LANPort)
	m.mu.Unlock()
	log.Printf("event=lan_listener_unavailable port=%d error=%s", m.status.LANPort, sanitizeLogValue(err.Error()))
}

func (m *Monitor) MarkDiscoveryStarted(method string) {
	m.mu.Lock()
	m.status.Discovery = "active"
	m.mu.Unlock()
	log.Printf("event=discovery_method_ready method=%s", sanitizeLogValue(method))
}

func (m *Monitor) MarkDiscoveryError(method string, err error) {
	m.mu.Lock()
	m.status.Discovery = "restarting"
	m.status.ClientAccess = "degraded"
	if m.status.Access == "available" {
		m.status.Access = "needs_attention"
	}
	m.status.Message = "Local discovery stopped and is being restarted."
	m.mu.Unlock()
	log.Printf("event=discovery_restarting method=%s error=%s", sanitizeLogValue(method), sanitizeLogValue(err.Error()))
}

func (m *Monitor) MarkDiscoveryUnavailable(err error) {
	m.mu.Lock()
	m.status.Discovery = "unavailable"
	m.status.Access = "needs_attention"
	m.status.ClientAccess = "unavailable"
	m.status.Message = "RelayPrint could not start local network discovery."
	m.mu.Unlock()
	log.Printf("event=discovery_unavailable error=%s", sanitizeLogValue(err.Error()))
}

func (m *Monitor) MarkEntry(self bool) {
	m.mu.Lock()
	m.status.Discovery = "active"
	if self {
		m.mu.Unlock()
		return
	}
	now := time.Now()
	m.lastOutboundPeer = now
	m.status.LastPeerSeenAt = now.UTC().Format(time.RFC3339)
	if m.status.Permission != "missing" {
		m.status.Permission = "available"
		m.status.PermissionBasis = "outbound-discovery-response"
	}
	m.status.ClientAccess = "available"
	attention := m.status.Permission == "missing" || m.status.Listener == "missing" || m.status.Listener == "unknown" || m.status.Firewall == "missing" || m.status.Firewall == "unknown"
	if !attention {
		m.status.Access = "available"
		m.status.Message = "A RelayPrint peer was discovered through an outbound local-network path."
	}
	m.mu.Unlock()
}

func (m *Monitor) MarkInbound() {
	m.mu.Lock()
	now := time.Now()
	m.lastInboundPeer = now
	m.status.LastPeerSeenAt = now.UTC().Format(time.RFC3339)
	if m.status.Permission != "missing" && m.status.Listener != "missing" && m.status.Firewall != "missing" {
		m.status.HostAccess = "available"
		if m.status.ClientAccess == "available" {
			m.status.Access = "available"
			m.status.Message = "Inbound hosting and outbound peer connectivity are confirmed."
		} else {
			m.status.Access = "needs_attention"
			m.status.Message = "A peer reached this host, but outbound local-network access is not confirmed."
		}
	}
	m.mu.Unlock()
}

func (m *Monitor) OpenSettings() error {
	if m.loopbackOnly {
		return errors.New("network settings are unavailable in loopback-only mode")
	}
	return openNetworkSettings()
}

type interfaceAddress struct {
	iface net.Interface
	ip    net.IP
}

func localLANInterfaces() ([]string, []interfaceAddress, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, nil, fmt.Errorf("list network interfaces: %w", err)
	}
	addresses := make([]string, 0)
	eligible := make([]interfaceAddress, 0)
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagMulticast == 0 || likelyVirtualInterface(iface.Name) {
			continue
		}
		ifaceAddresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range ifaceAddresses {
			ip, _, err := net.ParseCIDR(address.String())
			if err != nil || ip.To4() == nil || !(ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
				continue
			}
			addresses = append(addresses, ip.String())
			eligible = append(eligible, interfaceAddress{iface: iface, ip: ip})
		}
	}
	if len(eligible) == 0 {
		return []string{}, nil, errors.New("No active private LAN interface was found.")
	}
	sort.Strings(addresses)
	return addresses, eligible, nil
}

func likelyVirtualInterface(name string) bool {
	value := strings.ToLower(name)
	for _, marker := range []string{"awdl", "llw", "utun", "docker", "veth", "vmnet", "vethernet", "hyper-v", "virtualbox", "vbox", "tailscale", "zerotier"} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return strings.HasPrefix(value, "bridge")
}

func recentPeerEvidence(value, now time.Time) bool {
	return !value.IsZero() && !value.After(now) && now.Sub(value) <= peerEvidenceTTL
}

func (m *Monitor) setPermissionEvidence(probeErr error, peerConfirmed bool) {
	if peerConfirmed {
		m.status.Permission = "available"
		if m.status.PermissionBasis == "" || m.status.PermissionBasis == "runtime-probe" {
			m.status.PermissionBasis = "peer-connectivity"
		}
		return
	}
	m.status.PermissionBasis = "multicast-self-test"
	if probeErr == nil {
		m.status.Permission = "available"
	} else {
		m.status.Permission = "needs_attention"
	}
}

func multicastSelfProbe(ctx context.Context, interfaces []interfaceAddress) error {
	probeContext, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	groupIP := net.ParseIP(multicastProbeAddress)
	if groupIP == nil {
		return errors.New("invalid multicast probe address")
	}
	nonce := make([]byte, 24)
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("create multicast probe: %w", err)
	}
	failures := make([]string, 0, len(interfaces))
	recordFailure := func(candidate interfaceAddress, stage string, err error) {
		if len(failures) >= 3 {
			return
		}
		detail := "no loopback response"
		if err != nil {
			detail = sanitizeLogValue(err.Error())
		}
		failures = append(failures, fmt.Sprintf("%s/%s %s: %s", candidate.iface.Name, candidate.ip.String(), stage, detail))
	}

	for _, candidate := range interfaces {
		listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
		if err != nil {
			recordFailure(candidate, "listen", err)
			continue
		}
		packet := ipv4.NewPacketConn(listener)
		group := &net.UDPAddr{IP: groupIP, Port: listener.LocalAddr().(*net.UDPAddr).Port}
		if err := packet.JoinGroup(&candidate.iface, group); err != nil {
			recordFailure(candidate, "join", err)
			_ = packet.Close()
			continue
		}
		sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: candidate.ip, Port: 0})
		if err != nil {
			recordFailure(candidate, "bind", err)
			_ = packet.LeaveGroup(&candidate.iface, group)
			_ = packet.Close()
			continue
		}
		senderPacket := ipv4.NewPacketConn(sender)
		_ = senderPacket.SetMulticastLoopback(true)
		_ = senderPacket.SetMulticastInterface(&candidate.iface)
		_ = senderPacket.SetMulticastTTL(1)
		deadline := time.Now().Add(1200 * time.Millisecond)
		if contextDeadline, ok := probeContext.Deadline(); ok && contextDeadline.Before(deadline) {
			deadline = contextDeadline
		}
		_ = listener.SetDeadline(deadline)
		if _, err := senderPacket.WriteTo(nonce, nil, group); err == nil {
			buffer := make([]byte, 128)
			for {
				n, _, _, readErr := packet.ReadFrom(buffer)
				if readErr != nil {
					break
				}
				if bytes.Equal(buffer[:n], nonce) {
					_ = senderPacket.Close()
					_ = packet.LeaveGroup(&candidate.iface, group)
					_ = packet.Close()
					return nil
				}
			}
			recordFailure(candidate, "receive", nil)
		} else {
			recordFailure(candidate, "send", err)
		}
		_ = senderPacket.Close()
		_ = packet.LeaveGroup(&candidate.iface, group)
		_ = packet.Close()
		if probeContext.Err() != nil {
			break
		}
	}
	if len(failures) == 0 {
		return errors.New("multicast self-check did not receive its probe")
	}
	return fmt.Errorf("multicast self-check failed: %s", strings.Join(failures, "; "))
}

func sanitizeLogValue(value string) string {
	value = strings.ReplaceAll(value, "\n", " ")
	value = strings.ReplaceAll(value, "\r", " ")
	return strings.TrimSpace(value)
}

func effectiveFirewallStatus(firewall, profile string) string {
	return firewall
}
