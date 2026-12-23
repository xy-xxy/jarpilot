package server

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

// The node list tells the page whether an Agent reports service update times,
// and passes the times in the cached services through unchanged.
func TestNodeViewServiceUpdateTimes(t *testing.T) {
	h := NewHub("tok", filepath.Join(t.TempDir(), "nodes.json"))
	services := json.RawMessage(`[{"name":"app","state":"running","jar":"/opt/app/app.jar","backend_updated_at":1797584445000,"frontend_updated_at":1797584500000,"web_updated_at":{"/opt/app/web":1797584500000}}]`)
	h.nodes["new"] = &nodeEntry{info: proto.NodeInfo{ID: "new", Name: "a", ServiceUpdateTimes: true}, services: services}
	h.nodes["old"] = &nodeEntry{info: proto.NodeInfo{ID: "old", Name: "b"}}
	views := h.Nodes()
	if len(views) != 2 || views[0].ID != "new" || !views[0].ServiceUpdateTimes || views[1].ServiceUpdateTimes {
		t.Fatalf("service_update_times not passed through: %+v", views)
	}
	data, err := json.Marshal(views)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), `"service_update_times":true`); got != 1 {
		t.Fatalf("service_update_times appears %d times: %s", got, data)
	}
	for _, want := range []string{`"backend_updated_at":1797584445000`, `"frontend_updated_at":1797584500000`, `"web_updated_at":{"/opt/app/web":1797584500000}`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("node view misses %s: %s", want, data)
		}
	}
}

// Zero times are left out, so older pages and MCP clients see nothing new.
func TestServiceStatusOmitsZeroUpdateTimes(t *testing.T) {
	data, err := json.Marshal(proto.ServiceStatus{Name: "app", State: proto.StateStopped})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"backend_updated_at", "frontend_updated_at", "web_updated_at"} {
		if strings.Contains(string(data), field) {
			t.Fatalf("zero %s was not omitted: %s", field, data)
		}
	}
}
