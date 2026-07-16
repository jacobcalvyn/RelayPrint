//go:build darwin

package networkdiag

import (
	"context"
	"os/exec"
)

type platformResult struct {
	firewall            string
	profile             string
	listener            string
	detail              string
	requiresDeclaration bool
	settingsAction      bool
}

func inspectPlatform(context.Context, int) platformResult {
	return platformResult{
		firewall:            "not_applicable",
		profile:             "Local network",
		listener:            "bound",
		detail:              "macOS Local Network access is evaluated using multicast and real peer evidence",
		requiresDeclaration: true,
		settingsAction:      true,
	}
}

func openNetworkSettings() error {
	return exec.Command("open", "x-apple.systempreferences:com.apple.settings.PrivacySecurity.extension?Privacy_LocalNetwork").Start()
}
