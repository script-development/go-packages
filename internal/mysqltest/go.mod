module github.com/script-development/go-packages/internal/mysqltest

go 1.27

require (
	github.com/go-sql-driver/mysql v1.10.2
	github.com/script-development/go-packages v0.0.0
)

require filippo.io/edwards25519 v1.2.0 // indirect

replace github.com/script-development/go-packages => ../..
