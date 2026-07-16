//go:build !darwin && !windows

package networkdiag

import "context"

type platformResult struct {
	firewall            string
	profile             string
	listener            string
	detail              string
	requiresDeclaration bool
	settingsAction      bool
}

func inspectPlatform(context.Context, int) platformResult {
	return platformResult{firewall: "unknown", profile: "Local network", listener: "bound", detail: "No platform-specific firewall inspection is available"}
}

func openNetworkSettings() error {
	return nil
}
