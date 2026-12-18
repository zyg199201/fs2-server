package fs2server

import (
	"fs2server/internal/config"
	proto "fs2server/internal/protocol"
	"sync"
	"testing"
)

// TestDeliverMailOfflineConcurrentNoLoss 钉住离线投递的读-改-写竞态。
//
// offline 路径的真实并发威胁：两个 GM（两个 goroutine）同时给**同一个离线角色**
// 发信——两者 lookupSession 都为 nil，都走 offline 的 Load→append→Save。无锁时
// 后一个 SavePlayer 会用自己 Load 到的旧档覆盖前一个刚写入的邮件，丢信。
// 修复后整个 Load→append→Save 周期持同一把 atomicWriteLock 串行化，两封都保留。
func TestDeliverMailOfflineConcurrentNoLoss(t *testing.T) {
	const uid = uint32(100003)
	const n = 8
	dir := t.TempDir()
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线角色"}); err != nil {
		t.Fatalf("SavePlayer: %v", err)
	}
	s := &Server{Cfg: &config.ServerConfig{PlayersDir: dir}, RpcCfg: &proto.RpcConfig{},
		byUID: map[uint32]*session{}}

	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			attach := []MailAttach{{AttachID: uint64(i + 1), Type: "4",
				CType: "RW01001", Amount: 1, Name: "道具"}}
			if err := s.Mail().DeliverMail(uid, "补偿", "正文", "系统", attach); err != nil {
				t.Errorf("DeliverMail %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()

	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatalf("LoadPlayer: %v", err)
	}
	if len(st.Mailbox) != n {
		t.Fatalf("并发离线投递丢信：want %d 封，实得 %d", n, len(st.Mailbox))
	}
}
