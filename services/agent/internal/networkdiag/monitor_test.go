package networkdiag

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLocalLANInterfacesDoesNotReturnPublicOrLoopbackAddresses(t *testing.T) {
	addresses, _, err := localLANInterfaces()
	if err != nil {
		t.Skipf("no active private interface in the test environment: %v", err)
	}
	for _, address := range addresses {
		if address == "127.0.0.1" {
			t.Fatalf("loopback address was reported as a LAN address: %q", address)
		}
	}
}

func TestLoopbackMonitorDoesNotExposeLANState(t *testing.T) {
	monitor := NewLoopback("_relayprint._tcp")
	monitor.Check(context.Background())
	status := monitor.Snapshot()
	if status.LANPort != 0 || status.SettingsAction || len(status.Addresses) != 1 || status.Addresses[0] != "127.0.0.1" {
		t.Fatalf("loopback monitor exposed LAN state: %#v", status)
	}
}

func TestListenerFailureKeepsClientModeAvailable(t *testing.T) {
	monitor := New(53843, "_relayprint._tcp", true)
	monitor.MarkListenerUnavailable(errors.New("address already in use"))
	status := monitor.Snapshot()
	if status.Listener != "missing" || status.HostAccess != "blocked" || status.ClientAccess != "available" || status.LANPort != 53843 {
		t.Fatalf("listener failure disabled or misreported client mode: %#v", status)
	}
}

func TestDiscoveryDoesNotOverrideFirewallAttention(t *testing.T) {
	monitor := New(53843, "_relayprint._tcp", true)
	monitor.status.Access = "needs_attention"
	monitor.status.Permission = "needs_attention"
	monitor.status.Firewall = "missing"
	monitor.status.NetworkProfile = "Private"
	monitor.status.Message = "Firewall attention required."
	monitor.MarkEntry(true)
	status := monitor.Snapshot()
	if status.Access != "needs_attention" || status.Message != "Firewall attention required." {
		t.Fatalf("self discovery hid firewall attention: %#v", status)
	}
}

func TestFirewallRuleAppliesOnPublicAndPrivateProfiles(t *testing.T) {
	for _, profile := range []string{"Public", "Private", "DomainAuthenticated"} {
		if status := effectiveFirewallStatus("allowed", profile); status != "allowed" {
			t.Fatalf("valid firewall rule was rejected on %s: %s", profile, status)
		}
	}
}

func TestPeerEvidenceKeepsFallbackDiscoveryAvailable(t *testing.T) {
	now := time.Now()
	if !recentPeerEvidence(now.Add(-time.Minute), now) {
		t.Fatal("recent peer evidence was rejected")
	}
	if recentPeerEvidence(now.Add(-peerEvidenceTTL-time.Second), now) {
		t.Fatal("stale peer evidence was accepted")
	}
}

func TestSelfDiscoveryDoesNotClaimOutboundPermission(t *testing.T) {
	monitor := New(53843, "_relayprint._tcp", true)
	monitor.status.Access = "needs_attention"
	monitor.status.Permission = "needs_attention"
	monitor.status.ClientAccess = "degraded"
	monitor.MarkEntry(true)
	status := monitor.Snapshot()
	if status.Access != "needs_attention" || status.Permission != "needs_attention" || status.ClientAccess != "degraded" {
		t.Fatalf("self discovery claimed outbound access: %#v", status)
	}
}

func TestInboundPeerDoesNotClaimOutboundPermission(t *testing.T) {
	monitor := New(53843, "_relayprint._tcp", true)
	monitor.status.Access = "needs_attention"
	monitor.status.HostAccess = "configured"
	monitor.status.ClientAccess = "degraded"
	monitor.status.Permission = "needs_attention"
	monitor.status.Listener = "bound"
	monitor.status.Firewall = "not_applicable"
	monitor.status.NetworkProfile = "Local network"
	monitor.MarkInbound()
	status := monitor.Snapshot()
	if status.HostAccess != "available" || status.Access != "needs_attention" || status.ClientAccess != "degraded" || status.Permission != "needs_attention" {
		t.Fatalf("inbound peer claimed outbound access: %#v", status)
	}
}

func TestLikelyVirtualInterface(t *testing.T) {
	for _, name := range []string{"vEthernet (WSL)", "Hyper-V Virtual Ethernet", "DockerNAT", "awdl0", "utun4"} {
		if !likelyVirtualInterface(name) {
			t.Fatalf("virtual interface was accepted: %s", name)
		}
	}
	if likelyVirtualInterface("Wi-Fi") || likelyVirtualInterface("Ethernet") {
		t.Fatal("physical interface was classified as virtual")
	}
}

func TestPermissionEvidenceRemainsSeparateFromFirewallAndProfile(t *testing.T) {
	monitor := New(53843, "_relayprint._tcp", true)
	monitor.setPermissionEvidence(nil, false)
	if monitor.status.Permission != "available" {
		t.Fatalf("successful multicast was not accepted: %#v", monitor.status)
	}

	monitor.setPermissionEvidence(errors.New("multicast unavailable"), true)
	if monitor.status.Permission != "available" {
		t.Fatalf("peer connectivity was not accepted: %#v", monitor.status)
	}

	monitor.setPermissionEvidence(errors.New("multicast unavailable"), false)
	if monitor.status.Permission != "needs_attention" {
		t.Fatalf("missing permission evidence was accepted: %#v", monitor.status)
	}
}
