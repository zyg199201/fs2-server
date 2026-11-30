package test

// golden/migrate_test.db 丢失或想重建时，运行：
//
//	python test/gen_migrate_testdb.py
//
// 脚本在仓库内（test/gen_migrate_testdb.py），相对脚本位置输出，可再生、可审计。

import (
	"path/filepath"
	"testing"

	"fs2server"
)

func TestMigrateFromSQLite(t *testing.T) {
	dbPath := filepath.Join("golden", "migrate_test.db")
	outDir := t.TempDir()
	n, err := fs2server.MigrateFromSQLite(dbPath, outDir)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("migrated=%d want=2", n)
	}

	all, err := fs2server.ScanPlayers(outDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("scan got=%d", len(all))
	}
	// 至少验证 uid=1 (主公) 名字与门派
	for uid, st := range all {
		if st.UID == uid && st.School == 111 && st.Level == 50 {
			if st.Name != "主公" {
				t.Fatalf("name=%q", st.Name)
			}
			if st.HP != 1000 || st.HPMax != 1000 {
				t.Fatalf("hp mismatch")
			}
		}
	}
}
