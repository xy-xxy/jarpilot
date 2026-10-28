package agent

import (
	"database/sql"
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestDamengConnectionConfiguration(t *testing.T) {
	c := proto.DBConn{Name: "dm-main", Type: "dm", Host: "127.0.0.1", Port: 5236, User: "APP", Password: "p@ss:/?#", DBName: "BUSINESS"}
	if runtime.GOARCH == "386" {
		u, err := url.Parse(dmDSN(c))
		if err != nil || u.Scheme != "dm" || u.Host != "127.0.0.1:5236" || u.User.Username() != c.User || u.Query().Get("schema") != c.DBName || u.Query().Get("connectTimeout") != "8000" {
			t.Fatalf("Dameng DSN metadata: %v %v", u, err)
		}
		password, ok := u.User.Password()
		if !ok || password != c.Password || strings.Contains(dmDSN(c), c.Password) {
			t.Fatal("32-bit Dameng DSN did not escape credentials")
		}
	} else if got := dmDSN(c); !strings.Contains(got, "dm://APP:"+c.Password+"@127.0.0.1:5236?") || !strings.Contains(got, "&schema=BUSINESS") {
		t.Fatalf("Dameng mirror requires raw userinfo and schema: %q", got)
	}
	if err := validateDMConn(proto.DBConn{User: "BAD:USER"}); err == nil {
		t.Fatal("ambiguous Dameng username was accepted")
	}
	if err := validateDMConn(proto.DBConn{DBName: "SCHEMA&OTHER"}); err == nil {
		t.Fatal("ambiguous Dameng schema was accepted")
	}
	if redacted := redactSQLDataError(c, fmt.Errorf("dial failed: %s", dmDSN(c))).Error(); strings.Contains(redacted, c.Password) || strings.Contains(redacted, url.QueryEscape(c.Password)) {
		t.Fatal("Dameng connection error exposed the password")
	}
	drivers := sql.Drivers()
	found := false
	for _, name := range drivers {
		if name == "dm" {
			found = true
		}
	}
	if !found {
		t.Fatal("Dameng driver was not registered")
	}
	db, err := sqlOpen(c)
	if err != nil {
		t.Fatalf("Dameng connection could not be constructed: %v", err)
	}
	_ = db.Close()
	m := NewDBManager(t.TempDir())
	if err := m.Set(c); err != nil {
		t.Fatal(err)
	}
	list := m.List()
	if len(list) != 1 || list[0].Type != "dm" || list[0].DBName != "BUSINESS" || list[0].Password != "" {
		t.Fatalf("Dameng connection was not stored safely: %+v", list)
	}
	if _, err := m.Data(proto.DBDataPayload{Name: c.Name, Op: "tables"}); err == nil || !strings.Contains(err.Error(), "SQL 控制台") {
		t.Fatalf("Dameng visual-data limitation was not explicit: %v", err)
	}
}
