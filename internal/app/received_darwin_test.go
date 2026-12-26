package app

import (
	"os/exec"
	"strings"
	"testing"
)

// checkReceived checks that the system reads a file as in quarantine by
// Fumi.
func checkReceived(t *testing.T, path string) {
	t.Helper()
	b, err := exec.Command("osascript", "-l", "JavaScript", "-e", `
ObjC.import('Foundation')
function run(argv) {
	const v = Ref()
	$.NSURL.fileURLWithPath(argv[0]).getResourceValueForKeyError(v, $.NSURLQuarantinePropertiesKey, null)
	return v[0].description.js
}`, path).CombinedOutput()
	if err != nil || !strings.Contains(string(b), "LSQuarantineAgentName = Fumi;") {
		t.Errorf("quarantine %q, %v", b, err)
	}
}
