package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"jarpilot/internal/version"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyUpgradeChecksIntegrityAndPreservesSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "current")
	if err := os.WriteFile(src, []byte("old server"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, sha string
		size      int64
	}{
		{"hash", strings.Repeat("0", 64), 10}, {"size", "", 1},
	} {
		dst := filepath.Join(dir, tc.name)
		if err := copyUpgradeFile(src, dst, tc.sha, tc.size); err == nil {
			t.Fatal("bad metadata accepted")
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatal("failed stage retained")
		}
		got, _ := os.ReadFile(src)
		if string(got) != "old server" {
			t.Fatal("source changed")
		}
	}
}

func TestValidateServerRejectsOtherFiles(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-server")
	if err := os.WriteFile(file, []byte("#!/bin/sh\necho jarpilot-server version fake\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := validateServerBinary(file); err == nil {
		t.Fatal("shell script accepted as server")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validateServerBinary(exe); err == nil {
		t.Fatal("test binary accepted as server")
	}
}

func upgradeTestRequest(t *testing.T, contents []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	f, err := mw.CreateFormFile("file", "server.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(contents); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://console.example/api/server/upgrade", &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.SetBasicAuth("admin", "admin-secret")
	return r
}

func TestUpgradeAPIAuthenticationUploadAndBusy(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(paths.Base, "current-server")
	if err := os.WriteFile(exe, []byte("old server"), 0o755); err != nil {
		t.Fatal(err)
	}
	contents := bytes.Repeat([]byte("next server"), (5<<20)/11)
	spawned, scheduled, validateCalls := 0, 0, 0
	u := &ServerUpdater{dataDir: paths.Base, exe: exe, mode: "foreground",
		validate: func(path string) (string, error) {
			validateCalls++
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, contents) {
				t.Fatal("staged file differs from upload")
			}
			return "0.20.1", nil
		},
		spawn:    func(path string, p *UpgradePlan) error { spawned++; return nil },
		schedule: func(f func()) { scheduled++ },
	}
	cfg := &Config{Token: "tok", UIPassword: "admin-secret", ViewerPassword: "viewer-secret"}
	h := NewHandler(NewHub("tok", paths.NodesFile()), cfg, paths, nil, u)
	for _, tc := range []struct {
		name, pass, origin string
		want               int
	}{
		{"missing credentials", "", "", 401}, {"viewer", "viewer-secret", "", 403}, {"cross site", "admin-secret", "https://evil.example", 403},
	} {
		r := upgradeTestRequest(t, []byte("bad"))
		r.SetBasicAuth("u", tc.pass)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s HTTP %d", tc.name, w.Code)
		}
	}
	if validateCalls != 0 || spawned != 0 {
		t.Fatal("unauthorized upload reached updater")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, upgradeTestRequest(t, contents))
	if w.Code != http.StatusAccepted {
		t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
	}
	var response struct {
		ID  string `json:"upgrade_id"`
		SHA string `json:"sha256"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.ID == "" || response.SHA != fmt.Sprintf("%x", sha256.Sum256(contents)) || spawned != 1 || scheduled != 1 {
		t.Fatal("acceptance metadata incomplete")
	}
	if plan := u.Status(); plan.RequestedBy != "admin" {
		t.Fatalf("upgrade requester was not recorded: %q", plan.RequestedBy)
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "old server" {
		t.Fatal("HTTP handler replaced live executable before helper takeover")
	}
	entries, err := os.ReadDir(paths.UploadsDir())
	if err != nil || len(entries) != 0 {
		t.Fatal("upload temp not cleaned")
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, upgradeTestRequest(t, contents))
	if w.Code != http.StatusConflict || spawned != 1 {
		t.Fatalf("concurrent upgrade accepted: HTTP %d", w.Code)
	}
	for _, pass := range []string{"viewer-secret", "admin-secret"} {
		r := httptest.NewRequest(http.MethodGet, "/api/server/upgrade/status", nil)
		r.SetBasicAuth("u", pass)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if pass == "viewer-secret" && w.Code != 403 {
			t.Fatal("viewer can read upgrade status")
		}
		if pass == "admin-secret" && (w.Code != 200 || !strings.Contains(w.Body.String(), response.ID) || strings.Contains(w.Body.String(), exe)) {
			t.Fatal("incorrect admin status")
		}
	}
}

func TestPrepareUpgradeFailureDoesNotReplaceExecutable(t *testing.T) {
	for _, phase := range []string{"validate", "spawn"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			exe, src := filepath.Join(dir, "server"), filepath.Join(dir, "upload")
			if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
				t.Fatal(err)
			}
			u := &ServerUpdater{dataDir: dir, exe: exe, mode: "foreground", validate: func(string) (string, error) {
				if phase == "validate" {
					return "", errors.New("bad binary")
				}
				return "new", nil
			}, spawn: func(string, *UpgradePlan) error { return errors.New("helper failed") }}
			if _, err := u.prepare(src, fmt.Sprintf("%x", sha256.Sum256([]byte("new"))), 3); err == nil {
				t.Fatal("failed stage accepted")
			}
			data, _ := os.ReadFile(exe)
			if string(data) != "old" {
				t.Fatal("old program changed")
			}
			matches, _ := filepath.Glob(exe + ".*")
			if len(matches) != 0 {
				t.Fatalf("staging files retained: %v", matches)
			}
			if phase == "spawn" && u.Status().State != "failed" {
				t.Fatal("helper failure not recorded")
			}
		})
	}
}

func TestUpgradeReadyHasCurrentIdentity(t *testing.T) {
	dir := t.TempDir()
	u := &ServerUpdater{dataDir: dir, exe: filepath.Join(dir, "server")}
	p := &UpgradePlan{ID: "upgrade", Target: u.exe, State: "preparing", RunID: "nonce"}
	if err := saveUpgradePlan(u.planPath(), p); err != nil {
		t.Fatal(err)
	}
	if err := u.MarkReady(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(u.planPath() + ".ready"); !os.IsNotExist(err) {
		t.Fatal("old preparing process claimed ready")
	}
	p.State = "restarting"
	if err := saveUpgradePlan(u.planPath(), p); err != nil {
		t.Fatal(err)
	}
	if err := u.MarkReady(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(u.planPath() + ".ready")
	if err != nil {
		t.Fatal(err)
	}
	var got upgradeReady
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.RunID != "nonce" || got.Version != version.Version || got.PID != os.Getpid() {
		t.Fatalf("wrong ready marker: %+v", got)
	}
}
