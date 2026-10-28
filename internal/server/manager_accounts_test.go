package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagerManagesNonAdminAccountsWithoutGainingServerUpgrade(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	accounts, err := openAccounts(paths.UsersFile(), &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("manager1", "manager", "manager-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("worker", "developer", "worker-password-123"); err != nil {
		t.Fatal(err)
	}
	h := newHandler(NewHub("token", paths.NodesFile()), &Config{Token: "token"}, paths, nil, accounts)
	request := func(method, route, body string) int {
		t.Helper()
		r := httptest.NewRequest(method, route, strings.NewReader(body))
		r.SetBasicAuth("manager1", "manager-password-123")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, "/api/users", "", http.StatusOK},
		{http.MethodPost, "/api/users", `{"username":"ops","role":"operator","password":"operator-password-123"}`, http.StatusCreated},
		{http.MethodPost, "/api/users", `{"username":"super","role":"admin","password":"admin-password-123"}`, http.StatusForbidden},
		{http.MethodPost, "/api/users/worker/role", `{"role":"operator"}`, http.StatusOK},
		{http.MethodPost, "/api/users/worker/role", `{"role":"admin"}`, http.StatusForbidden},
		{http.MethodPost, "/api/users/worker/reset", `{"password":"new-worker-password-123"}`, http.StatusOK},
		{http.MethodDelete, "/api/users/ops", "", http.StatusOK},
		{http.MethodPost, "/api/users/admin/role", `{"role":"manager"}`, http.StatusForbidden},
		{http.MethodPost, "/api/users/admin/reset", `{"password":"new-admin-password-123"}`, http.StatusForbidden},
		{http.MethodDelete, "/api/users/admin", "", http.StatusForbidden},
		{http.MethodPost, "/api/server/upgrade", `{}`, http.StatusForbidden},
	} {
		if got := request(tc.method, tc.path, tc.body); got != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, got, tc.want)
		}
	}
	if _, ok := accounts.authenticate("admin", "initial-admin-password"); !ok {
		t.Fatal("manager changed super admin credential")
	}
}
