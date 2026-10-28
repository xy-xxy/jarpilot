package agent

import (
	"testing"

	"jarpilot/internal/proto"
)

func TestLatencyPingAction(t *testing.T) {
	c := testConnector(t, nil)
	data, err := c.handle(&proto.Message{Action: proto.ActionPing})
	if err != nil || string(data) != `{}` {
		t.Fatalf("ping response=%s err=%v", data, err)
	}
}
