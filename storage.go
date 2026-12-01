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

// AccountsPath 账号表落盘位置（单文件）。dir 传 Cfg.AccountsDir，
// 空值时回退到 "accounts"——**不能回退到 PlayersDir**，后者会被测试与运维
// 重定向（见 test/server_test.go 的 redirectLogoutSave），账号文件混进去会让
// 原子改名的目标已存在，留下 .tmp 使 TempDir 清理失败。
func AccountsPath(dir string) string {
	if dir == "" {
		dir = defaultAccountsDir
	}
	return filepath.Join(dir, "accounts.msgpack")
}

// SaveAccounts 把宽松模式的账号表原子写盘。
func SaveAccounts(dir string, accounts map[string]*Account) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := msgpack.Marshal(accounts)
	if err != nil {
		return err
	}
	final := AccountsPath(dir)
	tmp := final + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// LoadAccounts 读账号表；文件不存在视为空表（首次启动正常）。
func (s *Server) LoadAccounts() error {
	if s == nil || s.Cfg == nil {
		return nil
	}
	b, err := os.ReadFile(AccountsPath(s.Cfg.AccountsDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	accounts := map[string]*Account{}
	if err := msgpack.Unmarshal(b, &accounts); err != nil {
		return err
	}
	s.Accounts = accounts
	return nil
}

func SavePlayer(dir string, uid uint32, st *PlayerState) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	final := PlayerPath(dir, uid)
	tmp := final + ".tmp"
	b, err := msgpack.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func LoadPlayer(dir string, uid uint32) (*PlayerState, error) {
	b, err := os.ReadFile(PlayerPath(dir, uid))
	if err != nil {
		return nil, err
	}
	st := &PlayerState{}
	if err := msgpack.Unmarshal(b, st); err != nil {
		return nil, err
	}
	return st, nil
}

func ScanPlayers(dir string) (map[uint32]*PlayerState, error) {
	out := map[uint32]*PlayerState{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if filepath.Ext(name) != ".msgpack" {
			continue
		}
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
