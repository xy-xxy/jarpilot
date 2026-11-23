package agent

import (
	"os"
	"regexp"
	"testing"
)

// Every action the protocol defines must have a handler on the Agent.
func TestEveryProtocolActionHasHandler(t *testing.T) {
	data, err := os.ReadFile("../proto/proto.go")
	if err != nil {
		t.Fatal(err)
	}
	values := regexp.MustCompile(`\bAction\w+\s*=\s*"([^"]+)"`).FindAllStringSubmatch(string(data), -1)
	if len(values) < 80 {
		t.Fatalf("found only %d protocol actions; parser out of date?", len(values))
	}
	for _, match := range values {
		if actionHandlers[match[1]] == nil {
			t.Errorf("protocol action %q has no Agent handler", match[1])
		}
	}
	if len(actionHandlers) != len(values) {
		t.Errorf("%d handlers registered for %d protocol actions", len(actionHandlers), len(values))
	}
}
