// Package mysqltest runs the module's database tests against MySQL, in a module of its own so the
// root module requires no driver.
package mysqltest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/script-development/go-packages/internal/sessiontest"
	"github.com/script-development/go-packages/sqldialect"
)

// testDSNVariable names a MySQL server, in the driver's DSN form, as a user that may create a
// database. The tests make their own for each run and drop it after.
const testDSNVariable = "MYSQL_TEST_DSN"

// sessionsTable is what Laravel 13's schema builder sends MySQL for its sessions migration.
var sessionsTable = []string{
	"create table `sessions` (`id` varchar(255) not null, `user_id` bigint unsigned null, `ip_address` varchar(45) null, `user_agent` text null, `payload` longtext not null, `last_activity` int not null, primary key (`id`)) default character set utf8mb4 collate 'utf8mb4_unicode_ci'",
	"alter table `sessions` add index `sessions_user_id_index`(`user_id`)",
	"alter table `sessions` add index `sessions_last_activity_index`(`last_activity`)",
}

var database *mysql.Config

func TestMain(m *testing.M) {
	os.Exit(runWithDatabase(m))
}

func runWithDatabase(m *testing.M) (code int) {
	raw := os.Getenv(testDSNVariable)
	if raw == "" {
		return m.Run()
	}
	cfg, err := mysql.ParseDSN(raw)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mysqltest:", err)

		return 1
	}
	ctx := context.Background()
	server, err := open(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mysqltest:", err)

		return 1
	}
	defer server.Close()
	name := fmt.Sprintf("mysqltest_%d_%d", os.Getpid(), time.Now().UnixNano())
	if _, err := server.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		fmt.Fprintln(os.Stderr, "mysqltest: making the test database:", err)

		return 1
	}
	defer func() {
		if _, err := server.ExecContext(ctx, "DROP DATABASE "+name); err != nil {
			fmt.Fprintln(os.Stderr, "mysqltest: dropping the test database:", err)
			code = 1
		}
	}()

	cfg = cfg.Clone()
	cfg.DBName = name
	db, err := open(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mysqltest:", err)

		return 1
	}
	defer db.Close()
	for _, statement := range sessionsTable {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			fmt.Fprintln(os.Stderr, "mysqltest: making the sessions table:", err)

			return 1
		}
	}
	database = cfg

	return m.Run()
}

func open(cfg *mysql.Config) (*sql.DB, error) {
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}

	return sql.OpenDB(connector), nil
}

func openTestDatabase(t *testing.T) *sql.DB {
	t.Helper()
	if database == nil {
		if os.Getenv("CI") != "" {
			t.Fatal(testDSNVariable + " is unset, and CI runs every database test")
		}
		t.Skip(testDSNVariable + " is unset")
	}
	db, err := open(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	return db
}

func TestSessions(t *testing.T) {
	sessiontest.Run(t, sqldialect.MySQL, openTestDatabase)
}
