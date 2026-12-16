//go:build !386

package agent

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"sync"
	"sync/atomic"

	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const sqliteDriverAvailable = true

var (
	sqliteBaseDrvOnce sync.Once
	sqliteBaseDrv     driver.Driver
	sqliteBaseDrvErr  error
)

func getSQLiteBaseDriver() (driver.Driver, error) {
	sqliteBaseDrvOnce.Do(func() {
		tmp, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			sqliteBaseDrvErr = err
			return
		}
		sqliteBaseDrv = tmp.Driver()
		_ = tmp.Close()
	})
	return sqliteBaseDrv, sqliteBaseDrvErr
}

type hardenedSQLiteConnector struct {
	dsn    string
	drv    driver.Driver
	opened int32
}

func (c *hardenedSQLiteConnector) Connect(context.Context) (driver.Conn, error) {
	if !atomic.CompareAndSwapInt32(&c.opened, 0, 1) {
		return nil, fmt.Errorf("SQLite 会话连接已关闭，请重试")
	}
	return c.drv.Open(c.dsn)
}

func (c *hardenedSQLiteConnector) Driver() driver.Driver {
	return c.drv
}

func openSQLiteDB(ctx context.Context, dsn string) (*sql.DB, error) {
	drv, err := getSQLiteBaseDriver()
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(&hardenedSQLiteConnector{dsn: dsn, drv: drv})
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(0)
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_ATTACHED, 0); err != nil {
		_ = conn.Close()
		_ = db.Close()
		return nil, err
	}
	if err := conn.Close(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}
