package test

import (
	"os"
	"path/filepath"
	"testing"

	"fs2server"
)

func TestStorageRoundtrip(t *testing.T) {
	dir := t.TempDir()
	st := &fs2server.PlayerState{
		UID: 100001, Name: "zyg2012", School: 111, Level: 50,
		HP: 1000, MP: 500, HPMax: 1000, MPMax: 500,
		Attrs: map[string]uint64{"iAttack": 12, "iDefence": 6},
		Items: map[string]uint32{"ZH00103": 5, "DH00104": 100},
		Cash: 500, Yuanbao: 0,
	}
	if err := fs2server.SavePlayer(dir, st.UID, st); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "100001.msgpack")); err != nil {
		t.Fatalf("file missing: %v", err)
	}
	got, err := fs2server.LoadPlayer(dir, 100001)
	if err != nil { t.Fatal(err) }
	if got.UID != 100001 || got.Name != "zyg2012" || got.Level != 50 {
		t.Fatalf("mismatch: %+v", got)
	}
	if got.Attrs["iAttack"] != 12 {
		t.Fatalf("attr mismatch: %+v", got.Attrs)
	}
}

func TestStorageAtomicTmpCleanup(t *testing.T) {
	dir := t.TempDir()
	st := &fs2server.PlayerState{UID: 1, Name: "a"}
	_ = fs2server.SavePlayer(dir, st.UID, st)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Fatalf("tmp file leaked: %s", e.Name())
		}
	}
}

func TestStorageScan(t *testing.T) {
	dir := t.TempDir()
	for i, name := range []string{"a", "b", "c"} {
		st := &fs2server.PlayerState{UID: uint32(1000 + i), Name: name}
		_ = fs2server.SavePlayer(dir, st.UID, st)
	}
	all, err := fs2server.ScanPlayers(dir)
	if err != nil { t.Fatal(err) }
	if len(all) != 3 { t.Fatalf("scan got=%d want=3", len(all)) }
}