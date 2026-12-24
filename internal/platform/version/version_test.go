package version

import (
	"strings"
	"testing"
)

func TestInfoIncludesBuildMetadata(t *testing.T) {
	out := Info()
	for _, line := range []string{
		"atrium " + Version,
		"commit: " + Commit,
		"built: " + BuildDate,
	} {
		if !strings.Contains(out, line) {
			t.Fatalf("Info() missing %q:\n%s", line, out)
		}
	}
}
