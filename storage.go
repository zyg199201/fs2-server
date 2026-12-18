package fs2server

import (
	"fmt"
	"fs2server/internal/config"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"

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
		dir = config.DefaultAccountsDir
	}
	return filepath.Join(dir, "accounts.msgpack")
}

// atomicWriteLocks 保护「同一目标路径的原子写入」互斥（目标路径 → *sync.Mutex）。
//
// 为什么需要：SavePlayer / SaveAccounts 都是「写 tmp 再 rename 到 final」的
// 原子写。同一目标被并发写入时会有两个问题：
//  1. 固定 tmp 名（final + ".tmp"）会被对方覆盖，先完成的一方的 rename 会把
//     对方的内容当成自己的结果（静默写错），后者再 rename 时源已不在；
//  2. Windows 上并发 Rename 到同一目标会报 "Access is denied"
//     （MoveFileEx 的目标替换不是原子的）。
//
// 因此这里做两件事：每份目标一把锁串行化 rename；tmp 名带 pid + 序号保持唯一。
// 锁粒度是「每份存档一把」，不同玩家/不同账号表互不阻塞。
var atomicWriteLocks sync.Map

func atomicWriteLock(final string) *sync.Mutex {
	v, _ := atomicWriteLocks.LoadOrStore(final, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// tmpSeq 给 tmp 文件名提供进程内唯一后缀（与 pid 组合即可跨进程唯一）。
var tmpSeq atomic.Uint64

// writeFileAtomic 原子写：取「该目标」的锁后写入（内部加锁版）。
// 大多数调用方用它；需要把「读-改-写」整个周期纳入同一把锁的调用方
// （如离线邮件投递）改用 atomicWriteLock + writeFileAtomicLocked。
func writeFileAtomic(final string, b []byte) error {
	mu := atomicWriteLock(final)
	mu.Lock()
	defer mu.Unlock()
	return writeFileAtomicLocked(final, b)
}

// writeFileAtomicLocked 原子写：**假定调用方已持有 atomicWriteLock(final)**，不加锁。
// 供「Load→改→Save 整周期持同一把锁」的调用方使用，避免可重入死锁。
func writeFileAtomicLocked(final string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return err
	}

	tmp := fmt.Sprintf("%s.%d.%d.tmp", final, os.Getpid(), tmpSeq.Add(1))
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// SaveAccounts 把宽松模式的账号表原子写盘。
func SaveAccounts(dir string, accounts map[string]*Account) error {
	b, err := msgpack.Marshal(accounts)
	if err != nil {
		return err
	}
	return writeFileAtomic(AccountsPath(dir), b)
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
	b, err := msgpack.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomic(PlayerPath(dir, uid), b)
}

// SavePlayerLocked 写存档，**假定调用方已持有该存档路径的 atomicWriteLock**。
// 供「Load→改→Save 整周期持同一把锁」的调用方（离线邮件投递）使用，
// 与 logout / SaveMsg 走的 SavePlayer（内部取同一把锁）天然串行，互不覆盖。
func SavePlayerLocked(dir string, uid uint32, st *PlayerState) error {
	b, err := msgpack.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomicLocked(PlayerPath(dir, uid), b)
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
