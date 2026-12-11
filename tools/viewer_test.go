package tools

import (
	"os/exec"
	"testing"
)

func TestOfflineAndLiveLogTrapParsers(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to execute the browser JavaScript")
	}
	if output, err := exec.Command(node, "viewer_test.js").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
}
