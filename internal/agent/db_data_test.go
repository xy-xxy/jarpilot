package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func testDBDataManager(t *testing.T) (*DBManager, string) {
	t.Helper()
	m := NewDBManager(t.TempDir())
	if err := m.Set(proto.DBConn{Name: "main", Type: "mysql", Host: "localhost", Port: 3306, Password: "saved-secret"}); err != nil {
		t.Fatal(err)
	}
	return m, m.List()[0].Revision
}

func TestDBReadLocksRunConcurrentlyAndBoundSessions(t *testing.T) {
	m := NewDBManager(t.TempDir())
	unlocks := make([]func(), 64)
	for i := range unlocks {
		unlocks[i] = m.lockDBDataRead("main")
	}
	acquired := make(chan func(), 1)
	go func() { acquired <- m.lockDBDataRead("main") }()
	select {
	case unlock := <-acquired:
		unlock()
		t.Fatal("65th read entered despite 64 active sessions")
	case <-time.After(20 * time.Millisecond):
	}
	unlocks[0]()
	select {
	case unlock := <-acquired:
		unlock()
	case <-time.After(time.Second):
		t.Fatal("read slot did not reopen")
	}
	writer := make(chan func(), 1)
	go func() { writer <- m.lockDBData("main") }()
	select {
	case unlock := <-writer:
		unlock()
		t.Fatal("write entered while reads were active")
	case <-time.After(20 * time.Millisecond):
	}
	for _, unlock := range unlocks[1:] {
		unlock()
	}
	select {
	case unlock := <-writer:
		unlock()
	case <-time.After(time.Second):
		t.Fatal("writer did not resume after readers finished")
	}
}

func TestDBConnectionRevisionAndFailedPersistence(t *testing.T) {
	m, revision := testDBDataManager(t)
	if revision == "" || m.List()[0].Revision != revision {
		t.Fatal("unstable initial revision")
	}
	data, _ := json.Marshal(m.List())
	if strings.Contains(string(data), "saved-secret") {
		t.Fatal("connection listing leaked its password")
	}
	if _, _, err := m.getDataConn("main", "", true); err == nil {
		t.Fatal("write accepted missing connection revision")
	}
	token, err := m.issueDBDataToken("main", revision, "row", "items", "old snapshot")
	if err != nil {
		t.Fatal(err)
	}
	oldPath := m.path
	m.path = t.TempDir() // A directory must not be replaced with connection data.
	if err := m.Set(proto.DBConn{Name: "main", Type: "mysql", Host: "changed", Port: 3307, Revision: revision}); err == nil {
		t.Fatal("bad destination accepted")
	}
	if err := m.RemoveExpected("main", revision); err == nil {
		t.Fatal("failed removal accepted")
	}
	if m.List()[0].Revision != revision || m.List()[0].Host != "localhost" {
		t.Fatal("failed write published candidate configuration")
	}
	if _, err := m.takeDBDataToken(token, "main", revision, "row", "items"); err != nil {
		t.Fatal("failed persistence invalidated a usable snapshot", err)
	}
	m.path = oldPath
	if err := m.Set(proto.DBConn{Name: "main", Type: "mysql", Host: "localhost", Port: 3306, CreateOnly: true}); err == nil {
		t.Fatal("create replaced existing connection")
	}
	if err := m.Set(proto.DBConn{Name: "main", Type: "mysql", Host: "localhost", Port: 3306, Revision: revision}); err != nil {
		t.Fatal(err)
	}
	updated := m.List()[0].Revision
	if updated == revision || updated == "" {
		t.Fatal("successful save failed to change connection identity")
	}
	if _, _, err := m.getDataConn("main", revision, false); err == nil {
		t.Fatal("stale read accepted")
	}
	if err := m.RemoveExpected("main", revision); err == nil {
		t.Fatal("stale remove accepted")
	}
	if err := m.Set(proto.DBConn{Name: "main", Type: "mysql", Host: "new", Port: 3306, Revision: revision}); err == nil {
		t.Fatal("stale edit accepted")
	}
	stored, _ := m.get("main")
	if stored.Password != "saved-secret" {
		t.Fatal("password was not preserved")
	}
	file, err := os.ReadFile(filepath.Join(filepath.Dir(oldPath), "dbconns.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(file), "revision:") || strings.Contains(string(file), "create_only:") {
		t.Fatal("runtime identity persisted into credentials")
	}
	restarted := NewDBManager(filepath.Dir(oldPath))
	if restarted.List()[0].Revision == updated {
		t.Fatal("restart reused a stale runtime identity")
	}
}

func TestDBConnectionRenamePreservesPasswordAndRejectsConflicts(t *testing.T) {
	m, revision := testDBDataManager(t)
	if err := m.Set(proto.DBConn{Name: "taken", Type: "mysql", Host: "localhost", Port: 3306}); err != nil {
		t.Fatal(err)
	}
	rename := proto.DBConn{Name: "renamed", Type: "mysql", Host: "db.example", Port: 3307, Revision: revision}
	if err := m.Rename("main", proto.DBConn{Name: "taken", Type: "mysql", Host: "localhost", Port: 3306, Revision: revision}); err == nil {
		t.Fatal("rename overwrote existing connection")
	}
	if err := m.Rename("main", proto.DBConn{Name: "renamed", Type: "mysql", Host: "localhost", Port: 3306, Revision: "stale"}); err == nil {
		t.Fatal("rename accepted stale revision")
	}
	path := m.path
	m.path = t.TempDir()
	if err := m.Rename("main", rename); err == nil {
		t.Fatal("rename accepted failed persistence")
	}
	if _, exists := m.get("main"); !exists {
		t.Fatal("failed rename removed old connection")
	}
	m.path = path
	if err := m.Rename("main", rename); err != nil {
		t.Fatal(err)
	}
	if _, exists := m.get("main"); exists {
		t.Fatal("old connection remained")
	}
	stored, exists := m.get("renamed")
	if !exists || stored.Password != "saved-secret" || stored.Host != "db.example" || stored.Port != 3307 {
		t.Fatalf("renamed connection was not preserved: %+v", stored)
	}
	if _, _, err := m.getDataConn("renamed", revision, true); err == nil {
		t.Fatal("rename preserved stale revision")
	}
	restarted := NewDBManager(filepath.Dir(m.path))
	if _, exists := restarted.get("main"); exists {
		t.Fatal("old connection persisted")
	}
	if saved, exists := restarted.get("renamed"); !exists || saved.Password != "saved-secret" {
		t.Fatalf("renamed connection did not persist: %+v", saved)
	}
}

func TestDBSnapshotScopeSingleUseExpiryAndInvalidation(t *testing.T) {
	m, revision := testDBDataManager(t)
	issue := func() string {
		t.Helper()
		token, err := m.issueDBDataToken("main", revision, "sql-row", "orders", map[string]string{"id": "9007199254740993"})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	token := issue()
	for _, scope := range [][4]string{{"other", revision, "sql-row", "orders"}, {"main", "wrong", "sql-row", "orders"}, {"main", revision, "redis-key", "orders"}, {"main", revision, "sql-row", "other"}} {
		if _, err := m.takeDBDataToken(token, scope[0], scope[1], scope[2], scope[3]); err == nil {
			t.Fatal("cross-target token accepted")
		}
	}
	var wg sync.WaitGroup
	accepted := make(chan any, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if value, err := m.takeDBDataToken(token, "main", revision, "sql-row", "orders"); err == nil {
				accepted <- value
			}
		}()
	}
	wg.Wait()
	close(accepted)
	if len(accepted) != 1 {
		t.Fatal("snapshot was not single-use")
	}
	if (<-accepted).(map[string]string)["id"] != "9007199254740993" {
		t.Fatal("snapshot altered large identity")
	}
	token = issue()
	m.mu.Lock()
	entry := m.data.tokens[token]
	entry.expires = time.Now().Add(-time.Second)
	m.data.tokens[token] = entry
	m.mu.Unlock()
	if _, err := m.takeDBDataToken(token, "main", revision, "sql-row", "orders"); err == nil {
		t.Fatal("expired token accepted")
	}
	token = issue()
	if err := m.RemoveExpected("main", revision); err != nil {
		t.Fatal(err)
	}
	if _, err := m.takeDBDataToken(token, "main", revision, "sql-row", "orders"); err == nil {
		t.Fatal("removed connection retained token")
	}
	if err := m.Set(proto.DBConn{Name: "main", Type: "mysql", Host: "localhost", Port: 3306}); err != nil {
		t.Fatal(err)
	}
	if m.List()[0].Revision == revision {
		t.Fatal("recreated connection regained old identity")
	}
}

func TestDBSnapshotCacheIsBounded(t *testing.T) {
	m, revision := testDBDataManager(t)
	var first string
	for i := 0; i < dbDataTokenMaxCount+8; i++ {
		token, err := m.issueDBDataToken("main", revision, "row", "t", i)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = token
		}
	}
	if len(m.data.tokens) != dbDataTokenMaxCount {
		t.Fatal("snapshot count is unbounded")
	}
	if _, err := m.takeDBDataToken(first, "main", revision, "row", "t"); err == nil {
		t.Fatal("oldest snapshot was not evicted")
	}
	if _, err := m.issueDBDataToken("main", revision, "row", "t", strings.Repeat("x", dbDataTokenMaxEntry+1)); err == nil {
		t.Fatal("oversized snapshot accepted")
	}
	for i := 0; i < 12; i++ {
		if _, err := m.issueDBDataToken("main", revision, "row", "t", strings.Repeat("x", (2<<20)-100)); err != nil {
			t.Fatal(err)
		}
	}
	if m.data.tokenSize > dbDataTokenMaxBytes {
		t.Fatal("snapshot bytes are unbounded")
	}
}

func TestDBConfigurationWaitsForActiveOperation(t *testing.T) {
	m, revision := testDBDataManager(t)
	unlock := m.lockDBData("main")
	done := make(chan error, 1)
	go func() {
		done <- m.Set(proto.DBConn{Name: "main", Type: "mysql", Host: "new-target", Port: 3306, Revision: revision})
	}()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("config changed during operation: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	if m.List()[0].Host != "localhost" {
		unlock()
		t.Fatal("active target changed")
	}
	unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("configuration stayed blocked")
	}
}

func TestDBConfigAtomicReplacementAndUnsafeTargets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dbconns.yaml")
	if err := writeDBConfigAtomic(path, []byte("old credentials")); err != nil {
		t.Fatal(err)
	}
	if err := writeDBConfigAtomic(path, []byte("new credentials")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "new credentials" {
		t.Fatal("replacement failed", err)
	}
	assertPrivateConfig(t, path)
	if err := writeDBConfigAtomic(dir, []byte("must not replace directory")); err == nil {
		t.Fatal("directory target accepted")
	}
	link := filepath.Join(dir, "linked.yaml")
	if err := os.Symlink(path, link); err == nil {
		if err := writeDBConfigAtomic(link, []byte("must not follow link")); err == nil {
			t.Fatal("symlink target accepted")
		}
		data, _ := os.ReadFile(path)
		if string(data) != "new credentials" {
			t.Fatal("linked credentials were modified")
		}
	}
	leftovers, err := filepath.Glob(filepath.Join(dir, ".dbconns-*.tmp"))
	if err != nil || len(leftovers) != 0 {
		t.Fatal("temporary credential files leaked", err)
	}
}
