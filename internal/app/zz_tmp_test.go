package app

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestTmpDumpTables(t *testing.T) {
	db, err := sqlite.OpenAndMigrate(t.Context(), filepath.Join(t.TempDir(), "x.db"), sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT m.name, (SELECT group_concat(name, ',') FROM pragma_table_info(m.name)) FROM sqlite_master m WHERE type='table' ORDER BY m.name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n, c string
		_ = rows.Scan(&n, &c)
		fmt.Println(n, "|", c)
	}
}
