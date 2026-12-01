package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

// Every yes/no capability an Agent reports reaches the page through the
// machine list; the page hides features the Agent lacks, so one left out
// looks to users like an Agent that needs upgrading.
func TestNodeListCarriesEveryAgentCapability(t *testing.T) {
	// Capabilities only the Server itself uses: how it sends files to the
	// Agent, and how a jump Agent relays to the next one.
	internal := map[string]bool{"control_files": true, "relay_pipeline": true}
	var info proto.NodeInfo
	value := reflect.ValueOf(&info).Elem()
	var flags []string
	for i := 0; i < value.NumField(); i++ {
		field := value.Type().Field(i)
		if field.Type.Kind() != reflect.Bool {
			continue
		}
		value.Field(i).SetBool(true)
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		if !internal[name] {
			flags = append(flags, name)
		}
	}
	info.ID, info.Name = "n", "n"
	hub := NewHub("t", t.TempDir()+"/nodes.json")
	hub.nodes["n"] = &nodeEntry{conn: &agentConn{}, info: info}
	data, err := json.Marshal(hub.Nodes())
	if err != nil {
		t.Fatal(err)
	}
	var views []map[string]any
	if err := json.Unmarshal(data, &views); err != nil || len(views) != 1 {
		t.Fatalf("nodes: %s", data)
	}
	var missing []string
	for _, name := range flags {
		if views[0][name] != true {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("the machine list leaves out %v", missing)
	}
}
