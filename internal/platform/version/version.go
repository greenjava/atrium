// Package version holds the application version and build metadata.
package version

import "fmt"

// Build metadata. Release builds override these values through
// -ldflags "-X github.com/jwaechter/atrium/internal/platform/version.Version=...".
var (
	// Version is the Atrium application version.
	Version = "0.1.0"
	// Commit is the source revision the binary was built from.
	Commit = "unknown"
	// BuildDate is the UTC build timestamp.
	BuildDate = "unknown"
)

// Info returns the multi-line output of the atrium version command.
func Info() string {
	return fmt.Sprintf("atrium %s\ncommit: %s\nbuilt: %s\n", Version, Commit, BuildDate)
}
