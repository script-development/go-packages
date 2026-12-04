package session_test

import (
	"testing"

	"github.com/script-development/go-packages/internal/sessiontest"
	"github.com/script-development/go-packages/session"
	"github.com/script-development/go-packages/sqldialect"
)

func TestSessions(t *testing.T) {
	sessiontest.Run(t, sqldialect.Postgres, session.OpenTestDatabase)
}
