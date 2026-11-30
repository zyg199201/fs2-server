package fs2server

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"

	"github.com/vmihailenco/msgpack/v5"
)

func PlayerPath(dir string, uid uint32) string {
	return filepath.Join(dir, fmt.Sprintf("%d.msgpack", uid))
}

func SavePlayer(dir string, uid uint32, st *PlayerState) error {
	if err := os.MkdirAll(dir, 0o755); err != nil { return err }
	final := PlayerPath(dir, uid)
	tmp := final + ".tmp"
	b, err := msgpack.Marshal(st)
	if err != nil { return err }
	if err := os.WriteFile(tmp, b, 0o644); err != nil { return err }
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func LoadPlayer(dir string, uid uint32) (*PlayerState, error) {
	b, err := os.ReadFile(PlayerPath(dir, uid))
	if err != nil { return nil, err }
	st := &PlayerState{}
	if err := msgpack.Unmarshal(b, st); err != nil { return nil, err }
	return st, nil
}

func ScanPlayers(dir string) (map[uint32]*PlayerState, error) {
	out := map[uint32]*PlayerState{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) { return out, nil }
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if filepath.Ext(name) != ".msgpack" { continue }
		stem := name[:len(name)-len(".msgpack")]
		uid, err := strconv.ParseUint(stem, 10, 32)
		if err != nil {
			log.Printf("scan: skip %s: %v", name, err)
			continue
		}
		st, err := LoadPlayer(dir, uint32(uid))
		if err != nil {
			log.Printf("scan: skip %s: %v", name, err)
			continue
		}
		out[st.UID] = st
	}
	return out, nil
}