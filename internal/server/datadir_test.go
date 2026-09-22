package server

import (
	"path/filepath"
	"reflect"
	"testing"

	"jarpilot/internal/datadir"
)

func TestServerServiceKeepsSelectedAbsoluteDataDir(t *testing.T) {
	t.Setenv("JARPILOT_SERVER_HOME", "relative-server-data")
	data, err := datadir.Resolve(DefaultDataDir())
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.Abs("relative-server-data")
	if data != want || !reflect.DeepEqual(ServiceConfig(data).Arguments, []string{"run", "--data-dir", want}) {
		t.Fatalf("service arguments do not retain absolute data directory: %v", ServiceConfig(data).Arguments)
	}
}
