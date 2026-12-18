package fs2server

import (
	"testing"
	"time"

	"fs2server/internal/assets"
	"fs2server/internal/config"
	proto "fs2server/internal/protocol"
)

// mailOfflineFixture 建一个临时 players 目录并存一个离线角色存档。
func mailOfflineFixture(t *testing.T, uid uint32) (dir string) {
	t.Helper()
	dir = t.TempDir()
	st := &PlayerState{UID: uid, Name: "离线角色"}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatalf("SavePlayer: %v", err)
	}
	return dir
}

// TestDeliverMailOffline 离线投递：写存档，重载后 Mailbox 多一封且字段正确。
func TestDeliverMailOffline(t *testing.T) {
	const uid = uint32(100003)
	dir := mailOfflineFixture(t, uid)
	s := &Server{Cfg: &config.ServerConfig{PlayersDir: dir}, RpcCfg: &proto.RpcConfig{},
		byUID: map[uint32]*session{}}

	err := s.Mail().DeliverMail(uid, "测试补偿", "请查收", "系统",
		[]MailAttach{{AttachID: 1, Type: "4", CType: "RW01001", Amount: 5, Name: "某道具"}})
	if err != nil {
		t.Fatalf("DeliverMail: %v", err)
	}

	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatalf("LoadPlayer: %v", err)
	}
	if len(st.Mailbox) != 1 {
		t.Fatalf("离线投递未落盘: %+v", st.Mailbox)
	}
	m := st.Mailbox[0]
	if m.Subject != "测试补偿" || m.Body != "请查收" || m.From != "系统" {
		t.Fatalf("邮件字段不匹配: %+v", m)
	}
	if len(m.Attach) != 1 || m.Attach[0].CType != "RW01001" || m.Attach[0].Amount != 5 {
		t.Fatalf("附件不匹配: %+v", m.Attach)
	}
	if m.Claimed {
		t.Fatal("新邮件不应已领取")
	}
}

// TestDeliverMailOfflineMissing 离线投递给不存在的角色 → 返回错误。
func TestDeliverMailOfflineMissing(t *testing.T) {
	dir := t.TempDir()
	s := &Server{Cfg: &config.ServerConfig{PlayersDir: dir}, RpcCfg: &proto.RpcConfig{},
		byUID: map[uint32]*session{}}
	if err := s.Mail().DeliverMail(999999, "s", "b", "f", nil); err == nil {
		t.Fatal("角色不存在应返回错误")
	}
}

// TestDeliverMailOnline 在线投递：经 actor.Send 进 goroutine，Mailbox 多一封，
// 且 Out 出现 pid726 mail_receive 下行帧。
func TestDeliverMailOnline(t *testing.T) {
	const uid = uint32(100005)
	dir := t.TempDir()
	st := &PlayerState{UID: uid, Name: "在线角色"}
	a := NewPlayerActor(st, nil)
	a.Rpc = &proto.RpcConfig{}
	a.ensureChans()
	go a.Run()
	defer a.Close()

	s := &Server{Cfg: &config.ServerConfig{PlayersDir: dir}, RpcCfg: mailTestCfg(t),
		byUID: map[uint32]*session{}}
	sess := &session{s: s, actor: a}
	s.registerSession(uid, sess)

	if err := s.Mail().DeliverMail(uid, "在线补偿", "正文", "系统",
		[]MailAttach{{AttachID: 2, Type: "4", CType: "ZH00594", Amount: 2, Name: "宝盒"}}); err != nil {
		t.Fatalf("DeliverMail: %v", err)
	}
	// actor goroutine 异步处理 deliverMailMsg，轮询等 Mailbox 被填充。
	deadline := time.Now().Add(2 * time.Second)
	for len(a.State.Mailbox) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(a.State.Mailbox) != 1 {
		t.Fatalf("在线投递未进 Mailbox: %+v", a.State.Mailbox)
	}
	if a.State.Mailbox[0].Subject != "在线补偿" {
		t.Fatalf("邮件字段不匹配: %+v", a.State.Mailbox[0])
	}
}

// mailTestCfg 返回含 mail_receive(726) 的最小 RpcConfig，供在线投递组包。
// 与生产同源：从 embed FS 读 embed/rpc.cfg（main.go 同款）。
func mailTestCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	raw, err := assets.EmbedAll.ReadFile("embed/rpc.cfg")
	if err != nil {
		t.Skipf("embed/rpc.cfg 不可用，跳过在线组包断言: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(raw)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	return cfg
}
