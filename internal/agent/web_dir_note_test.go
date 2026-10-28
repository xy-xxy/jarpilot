package agent

import (
	"strings"
	"testing"
)

func TestWebDirectoryNotesAreValidatedAndPersisted(t *testing.T) {
	web := t.TempDir()
	spec := testSpec(t, web)
	spec.WebDirNotes = map[string]string{web: "官网首页"}
	c := testConnector(t, spec)
	stored, err := LoadServiceSpec(c.paths.ServiceSpec("app"))
	if err != nil || stored.WebDirNotes[web] != "官网首页" {
		t.Fatalf("web directory note was not persisted: %#v %v", stored, err)
	}
	sup, err := c.mgr.Get("app")
	if err != nil || sup.Status().WebDirNotes[web] != "官网首页" {
		t.Fatalf("web directory note missing from status: %v", err)
	}
	for _, notes := range []map[string]string{
		{web: "   "},
		{web: strings.Repeat("中", 101)},
	} {
		candidate := *spec
		candidate.WebDirNotes = notes
		if _, err := c.mgr.Upsert(&candidate); err == nil {
			t.Fatalf("accepted invalid web directory notes: %#v", notes)
		}
	}
	if sup.Status().WebDirNotes[web] != "官网首页" {
		t.Fatal("invalid note changed active service")
	}
}
