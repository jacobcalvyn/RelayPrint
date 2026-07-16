package main

import "testing"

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
