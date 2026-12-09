package fs2server

// 一次性迁移：把 Python 老存档 accounts.db（fs2_emu/accounts.py 定义的
// accounts / characters 两张表）搬到 players/*.msgpack。
//
// 迁移完成后由调用方归档原 .db（本包不删文件）。

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

// MigrateFromSQLite 把 dbPath 指向的 SQLite 存档里 characters 表的每一行，
// 转成一个 PlayerState 并落盘到 playersDir/<id>.msgpack。返回迁移条数。
func MigrateFromSQLite(dbPath, playersDir string) (int, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return 0, fmt.Errorf("migrate: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		return 0, fmt.Errorf("migrate: open %s: %w", dbPath, err)
	}
	// 读模式打开老存档，避免 modernc 驱动尝试创建 WAL/journal 副产物。
	if _, err := db.Exec("PRAGMA query_only=ON"); err != nil {
		return 0, err
	}

	rows, err := db.Query("SELECT * FROM characters")
	if err != nil {
		return 0, fmt.Errorf("migrate: query characters: %w", err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return 0, err
	}

	if err := os.MkdirAll(playersDir, 0o755); err != nil {
		return 0, err
	}

	n := 0
	for rows.Next() {
		vals := make([]interface{}, len(cols))
		ptrs := make([]interface{}, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return 0, fmt.Errorf("migrate: scan: %w", err)
		}
		st := rowToState(cols, vals)
		if st.UID == 0 {
			return 0, fmt.Errorf("migrate: row without id (ums=%q name=%q)", st.UMS, st.Name)
		}
		if err := SavePlayer(playersDir, st.UID, st); err != nil {
			return 0, fmt.Errorf("migrate: save uid=%d: %w", st.UID, err)
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return n, fmt.Errorf("migrate: rows: %w", err)
	}
	return n, nil
}

// migrateCharacter 按 map 形式接收一行（列名 → 值），便于离线批处理与单测。
// 与 rowToState 共用同一份列名→字段映射。
func migrateCharacter(row map[string]interface{}) *PlayerState {
	cols := make([]string, 0, len(row))
	vals := make([]interface{}, 0, len(row))
	for k, v := range row {
		cols = append(cols, k)
		vals = append(vals, v)
	}
	return rowToState(cols, vals)
}

// rowToState 按 accounts.py 的 characters 列名映射到 PlayerState。
// 列名驱动而非位置驱动：老库经 ALTER TABLE 加过列，列序不稳定。
func rowToState(cols []string, vals []interface{}) *PlayerState {
	st := &PlayerState{Attrs: map[string]uint64{}}
	for i, c := range cols {
		if i >= len(vals) {
			break
		}
		v := vals[i]
		n := toInt64(v)
		switch c {
		case "id":
			st.UID = uint32(n)
		case "ums":
			st.UMS = toString(v)
		case "name":
			st.Name = toString(v)
		case "server_id":
			st.ServerID = int32(n)
		case "icon":
			st.Icon = int32(n)
		case "level":
			st.Level = uint32(n)
		case "jingjie":
			st.JIngjie = uint32(n)
		case "school":
			st.School = int32(n)
		case "hp":
			st.HP = clampUint32(n)
		case "hp_max":
			st.HPMax = clampUint32(n)
		case "mp":
			st.MP = clampUint32(n)
		case "mp_max":
			st.MPMax = clampUint32(n)
		case "exp":
			st.Exp = uint32(n)
		case "exp_next":
			st.ExpNext = uint32(n)
		case "cash":
			st.Cash = uint64(n)
		case "yuanbao":
			st.Yuanbao = uint64(n)
		case "faction":
			st.Faction = toString(v)
		case "title":
			st.Title = toString(v)
		case "skills":
			st.Skills = parseSkills(toString(v))
		case "depart":
			st.Depart = int32(n)
		case "shortcuts":
			st.Shortcuts = toString(v)
		case "pet_icon":
			st.PetIcon = int32(n)
		case "pets":
			st.Pets = parsePets(toString(v))
		case "fight_summon_id":
			st.FightSummonID = uint32(n)
		case "created_at":
			st.CreatedAt = toString(v)
		case "attack":
			st.Attrs["iAttack"] = uint64(n)
		case "defence":
			st.Attrs["iDefence"] = uint64(n)
		case "speed":
			st.Attrs["iSpeed"] = uint64(n)
		case "mingzhong":
			st.Attrs["iMingzhong"] = uint64(n)
		case "qiangdi":
			st.Attrs["iQiangdi"] = uint64(n)
		case "qiangshui":
			st.Attrs["iQiangshui"] = uint64(n)
		case "qiangfeng":
			st.Attrs["iQiangfeng"] = uint64(n)
		case "qianghuo":
			st.Attrs["iQianghuo"] = uint64(n)
		case "kangdi":
			st.Attrs["iKangdi"] = uint64(n)
		case "kangshui":
			st.Attrs["iKangshui"] = uint64(n)
		case "kangfeng":
			st.Attrs["iKangfeng"] = uint64(n)
		case "kanghuo":
			st.Attrs["iKanghuo"] = uint64(n)
		case "fashu_chuantou":
			st.Attrs["iFashuChuantou"] = uint64(n)
		case "baoji":
			st.Attrs["iBaoji"] = uint64(n)
		}
	}
	return st
}

// parseSkills 解析 "11010,11011" 形式的技能 id 串。
func parseSkills(s string) []uint32 {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]uint32, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			continue
		}
		out = append(out, uint32(n))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// parsePets 解析 [{"typeid":11011}] 形式的宠物栏。解析失败返回 nil，
// 不阻断整表迁移。
func parsePets(s string) []map[string]interface{} {
	s = strings.TrimSpace(s)
	if s == "" || s == "[]" {
		return nil
	}
	var out []map[string]interface{}
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil
	}
	return out
}

// toInt64 兼容 modernc 驱动的 []byte / int64 / float64 / nil 返回类型。
func toInt64(v interface{}) int64 {
	switch t := v.(type) {
	case nil:
		return 0
	case int64:
		return t
	case int:
		return int64(t)
	case int32:
		return int64(t)
	case float64:
		return int64(t)
	case []byte:
		return int64(atoi64(string(t)))
	case string:
		return atoi64(t)
	}
	return 0
}

func atoi64(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func toString(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case []byte:
		return string(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprintf("%v", t)
	}
}

// clampUint32 把外部导入的数值夹到 uint32 范围，避免负数/超大值静默回绕。
func clampUint32(n int64) uint32 {
	if n <= 0 {
		return 0
	}
	if n > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(n)
}
