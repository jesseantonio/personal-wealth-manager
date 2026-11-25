// Package migrations embute as migrações goose do schema do Core.
package migrations

import "embed"

// FS contém os arquivos .sql, na raiz.
//
//go:embed *.sql
var FS embed.FS
