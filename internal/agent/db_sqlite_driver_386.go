//go:build 386

package agent

import (
	"context"
	"database/sql"
	"fmt"
)

const sqliteDriverAvailable = false

func openSQLiteDB(_ context.Context, _ string) (*sql.DB, error) {
	return nil, fmt.Errorf("32 位 Windows Agent 暂不内置 SQLite 查询引擎，请使用 64 位 Agent")
}
