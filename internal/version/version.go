// Package version reports the version of the gowire binary.
package version

import "runtime/debug"

// version is set at build time by the release pipeline:
//
//	go build -ldflags "-X github.com/escalopa/gowire/internal/version.version=v1.2.3"
var version = ""

// devel is reported when no version information is available,
// e.g. for a plain `go build` inside the repository.
const devel = "(devel)"

// Get returns the gowire version. It prefers the value injected at build
// time, then falls back to the module version recorded by `go install`.
func Get() string {
	return resolve(version, debug.ReadBuildInfo)
}

func resolve(injected string, readBuildInfo func() (*debug.BuildInfo, bool)) string {
	if injected != "" {
		return injected
	}
	if info, ok := readBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return devel
}
