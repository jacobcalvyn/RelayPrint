package buildinfo

import "runtime"

const ProtocolVersion = 3

// Version and Commit are injected by scripts/build-agent.mjs. The defaults
// keep direct `go test` and `go run` builds explicit instead of pretending to
// be a packaged release.
var (
	Version = "0.0.0-dev"
	Commit  = "development"
)

type Info struct {
	Version         string `json:"version"`
	Commit          string `json:"commit"`
	ProtocolVersion int    `json:"protocolVersion"`
	OS              string `json:"os"`
	Arch            string `json:"arch"`
}

func Current() Info {
	return Info{
		Version: Version, Commit: Commit, ProtocolVersion: ProtocolVersion,
		OS: runtime.GOOS, Arch: runtime.GOARCH,
	}
}
