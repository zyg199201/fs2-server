package fs2server

import (
	authpkg "fs2server/internal/auth"
	"fs2server/internal/config"
	"testing"
)

// active_ums_internal_test.go —— 跨连接账号继承（真机回退 bug 的回归守卫）。
// 真机现象：验证服连接 verify 设 ums，游戏服连接只发 63/66，若不继承
// ACTIVE_UMS 则建号 UMS=""、273 返回空列表，客户端建号后回退到创建界面。

func TestActiveUMSInheritance(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(&config.ServerConfig{PlayersDir: dir, AccountsDir: dir})
	srv.World = NewWorld()

	// 连接 A：verify(pid=60) 设 ums
	authpkg.SetActiveUMS("")
	sessA, _ := captureSession(t, srv)
	p := append(le32t(60), le32t(uint32(len("zyg2012")))...)
	p = append(p, []byte("zyg2012")...)
	p = append(p, le32t(uint32(len("pwd")))...)
	p = append(p, []byte("pwd")...)
	p = append(p, le32t(1)...)
	srv.Login().handleLogin(sessA, 60, p)
	if authpkg.GetActiveUMS() != "zyg2012" {
		t.Fatalf("verify 后 ACTIVE_UMS=%q", authpkg.GetActiveUMS())
	}

	// 连接 B：只有 use_login_key(63) 和 new_uid(66)，没有 verify
	sessB, _ := captureSession(t, srv)
	p63 := append(le32t(63), le32t(uint32(len("stubkey01")))...)
	p63 = append(p63, []byte("stubkey01")...)
	srv.Login().handleLogin(sessB, 63, p63)
	if sessB.ums != "zyg2012" {
		t.Fatalf("use_login_key 后 sess.ums=%q，期望继承 zyg2012", sessB.ums)
	}

	// 建号：UMS 必须继承，否则 UIDsForUMS 查不到
	p66 := append(le32t(66), le32t(10001)...)
	p66 = append(p66, le32t(0)...)
	p66 = append(p66, le32t(uint32(len("新号")))...)
	p66 = append(p66, []byte("新号")...)
	srv.Login().handleLogin(sessB, 66, p66)
	chars := srv.Login().UIDsForUMS("zyg2012")
	if len(chars) != 1 || chars[0].Name != "新号" {
		t.Fatalf("建号后 zyg2012 的角色列表=%+v，期望含「新号」", chars)
	}
	// 落盘的角色 UMS 也应是 zyg2012，不是空串
	for _, st := range srv.Players {
		if st.UMS != "zyg2012" {
			t.Fatalf("角色 UMS=%q，期望 zyg2012", st.UMS)
		}
	}
}
