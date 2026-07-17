package main

import (
	"errors"
	"net"
	"net/http"
	"testing"
)

func TestResolveNetworkScope(t *testing.T) {
	tests := []struct {
		name      string
		requested string
		demo      bool
		devToken  string
		want      networkScope
		wantErr   bool
	}{
		{name: "production auto", requested: "auto", want: scopeLAN},
		{name: "demo auto", requested: "auto", demo: true, want: scopeLoopback},
		{name: "browser development auto", requested: "auto", devToken: "local-token", want: scopeLoopback},
		{name: "explicit loopback", requested: "loopback", want: scopeLoopback},
		{name: "explicit lan", requested: "lan", demo: true, want: scopeLAN},
		{name: "invalid", requested: "internet", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := resolveNetworkScope(test.requested, test.demo, test.devToken)
			if test.wantErr {
				if err == nil {
					t.Fatal("invalid network scope was accepted")
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("resolve network scope: got=%q err=%v want=%q", got, err, test.want)
			}
		})
	}
}

func TestHTTPServerHasFiniteResourceLimits(t *testing.T) {
	server := newHTTPServer(http.NotFoundHandler())
	if server.ReadHeaderTimeout <= 0 || server.ReadTimeout <= 0 || server.WriteTimeout <= 0 || server.IdleTimeout <= 0 {
		t.Fatalf("HTTP server has an unbounded timeout: %#v", server)
	}
	if server.MaxHeaderBytes != 64*1024 {
		t.Fatalf("unexpected header limit: %d", server.MaxHeaderBytes)
	}
}

func TestValidateLoopbackPort(t *testing.T) {
	for _, port := range []int{0, 53845, 65535} {
		if err := validateLoopbackPort(port); err != nil {
			t.Fatalf("valid port %d was rejected: %v", port, err)
		}
	}
	for _, port := range []int{-1, 65536} {
		if err := validateLoopbackPort(port); err == nil {
			t.Fatalf("invalid port %d was accepted", port)
		}
	}
}

func TestListenLANDoesNotFallBackFromRequestedPort(t *testing.T) {
	expectedErr := errors.New("address already in use")
	calls := 0
	listener, err := listenLANWith(func(network, address string) (net.Listener, error) {
		calls++
		if network != "tcp" || address != "0.0.0.0:53843" {
			t.Fatalf("unexpected listen target: network=%q address=%q", network, address)
		}
		return nil, expectedErr
	}, 53843)
	if listener != nil || !errors.Is(err, expectedErr) || calls != 1 {
		t.Fatalf("listener failure was not returned directly: listener=%v err=%v calls=%d", listener, err, calls)
	}
}
