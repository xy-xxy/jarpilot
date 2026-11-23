package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestAgentUpgradePendingBlocksOtherControlOperations(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	manager := NewManager(cfg, paths)
	connector := &Connector{cfg: cfg, mgr: manager, paths: paths}
	if err := manager.BeginUpgradePending(); err != nil {
		t.Fatal(err)
	}
	if !manager.UpgradeInProgress() {
		t.Fatal("upload stage was not marked upgrading")
	}
	if err := manager.BeginUpgradePending(); err == nil {
		t.Fatal("parallel upgrade accepted")
	}
	payload, _ := json.Marshal(map[string]string{"name": "app"})
	if _, err := connector.handle(&proto.Message{Action: proto.ActionStart, Name: "app", Payload: payload}); err == nil || !strings.Contains(err.Error(), "正在交接") {
		t.Fatalf("service start not blocked: %v", err)
	}
	if _, err := connector.handle(&proto.Message{Action: proto.ActionRelayOpen}); err == nil || !strings.Contains(err.Error(), "正在交接") {
		t.Fatalf("relay open not blocked: %v", err)
	}
	manager.EndUpgradePending()
	if manager.UpgradeInProgress() {
		t.Fatal("failed upgrade remained pending")
	}
	if _, err := connector.AgentUpdate(proto.PutFilePayload{}); err == nil {
		t.Fatal("invalid upgrade unexpectedly succeeded")
	}
	if manager.UpgradeInProgress() {
		t.Fatal("failed Agent upgrade kept pending gate")
	}
}
