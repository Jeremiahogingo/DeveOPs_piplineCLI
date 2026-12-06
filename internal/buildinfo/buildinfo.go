// Package buildinfo contains build metadata that can be overridden at link time.
package buildinfo

import "fmt"

const Name = "devops"

// These variables are intended to be overridden with -ldflags during release builds.
var (
	Version   = "0.1.0-dev"
	Commit    = "unknown"
	BuildDate = "unknown"
)

// String returns a concise, human-readable description of this build.
func String() string {
	return fmt.Sprintf("%s version %s (commit: %s, built: %s)", Name, Version, Commit, BuildDate)
}
