package fs2server

// login_password_internal_test.go —— 登录界面「注册 + 登录」凭据校验回归守卫。
//
// 真机 bug（2026/12/07 11:28 player02 连错三次）：
// 客户端登录面板发的是 md5(明文)（login_panel.lua.dec:552 win32.GetStrMD5），
// 注册面板/账号表存的却是明文，严格 == 比较必然失败。
// 本文件同时覆盖「摘要 ↔ 明文」双向互换，以及未注册账号自动建号。

import (
	authpkg "fs2server/internal/auth"
	"fs2server/internal/config"
	"testing"
)

// verifyPayload 模拟 60 rpc_server_verify：[pid][str ums][str pwd][i32 ums_type]
func verifyPayload(ums, pwd string) []byte {
	p := append(le32t(60), le32t(uint32(len(ums)))...)
	p = append(p, []byte(ums)...)
	p = append(p, le32t(uint32(len(pwd)))...)
	p = append(p, []byte(pwd)...)
	p = append(p, le32t(1)...)
	return p
}

// registerPayload 模拟 71 rpc_server_fast_register（应答 260 register_return）：
// [pid][str ums][str pwd][str licence][str real_name][str idcard]
func registerPayload(ums, pwd string) []byte {
	p := append(le32t(71), le32t(uint32(len(ums)))...)
	p = append(p, []byte(ums)...)
	for _, s := range []string{pwd, "", "", ""} {
		p = append(p, le32t(uint32(len(s)))...)
		p = append(p, []byte(s)...)
	}
	return p
}

func newLoginTestServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	srv := NewServer(&config.ServerConfig{PlayersDir: dir, AccountsDir: dir})
	srv.World = NewWorld()
	authpkg.SetActiveUMS("")
	return srv
}

// TestVerifyAutoRegisterAndPassword 首次登录自动建号；之后再登录必须凭据正确。
func TestVerifyAutoRegisterAndPassword(t *testing.T) {
	srv := newLoginTestServer(t)

	// 第一次：账号不存在 → 自动注册，存的就是客户端这次发来的摘要。
	sess1, _ := captureSession(t, srv)
	srv.Login().handleLogin(sess1, 60, verifyPayload("alice", authpkg.MD5Hex("pw1")))
	if sess1.ums != "alice" {
		t.Fatalf("首次登录应自动注册并通过，sess.ums=%q", sess1.ums)
	}
	if acc := srv.Accounts["alice"]; acc == nil || acc.Password != authpkg.MD5Hex("pw1") {
		t.Fatalf("自动注册的账号记录不正确: %+v", acc)
	}

	// 已注册 + 错误密码：拒绝。
	sess2, _ := captureSession(t, srv)
	srv.Login().handleLogin(sess2, 60, verifyPayload("alice", authpkg.MD5Hex("bad")))
	if sess2.ums == "alice" {
		t.Fatalf("密码错误不应通过登录")
	}

	// 已注册 + 正确密码（摘要相同）：通过。
	sess3, _ := captureSession(t, srv)
	srv.Login().handleLogin(sess3, 60, verifyPayload("alice", authpkg.MD5Hex("pw1")))
	if sess3.ums != "alice" {
		t.Fatalf("密码正确应通过登录，sess.ums=%q", sess3.ums)
	}
}

// TestVerifyPlaintextAccountAcceptsMD5 账号表存明文（注册接口 / setpasswd 写入），
// 登录面板发明文摘要 —— 必须通过，这正是 player01..05 卡在登录界面的真机场景。
func TestVerifyPlaintextAccountAcceptsMD5(t *testing.T) {
	srv := newLoginTestServer(t)
	srv.Accounts["player02"] = &Account{UMS: "player02", Password: "775412699", UMSType: 1}

	// 密码正确（客户端发 md5 摘要）。
	sess, _ := captureSession(t, srv)
	srv.Login().handleLogin(sess, 60, verifyPayload("player02", authpkg.MD5Hex("775412699")))
	if sess.ums != "player02" {
		t.Fatalf("明文存档 + md5 提交应通过，sess.ums=%q", sess.ums)
	}

	// 密码错误。
	sess2, _ := captureSession(t, srv)
	srv.Login().handleLogin(sess2, 60, verifyPayload("player02", authpkg.MD5Hex("775412698")))
	if sess2.ums == "player02" {
		t.Fatalf("错误密码不应通过")
	}
}

// TestVerifyMD5AccountAcceptsPlaintext 反向口径：存档是摘要、提交是明文
// （flang == "vn" 的语言包登录面板不哈希），也要能登录。
func TestVerifyMD5AccountAcceptsPlaintext(t *testing.T) {
	srv := newLoginTestServer(t)
	srv.Accounts["zyg2013"] = &Account{UMS: "zyg2013", Password: authpkg.MD5Hex("775412699"), UMSType: 1}

	sess, _ := captureSession(t, srv)
	srv.Login().handleLogin(sess, 60, verifyPayload("zyg2013", "775412699"))
	if sess.ums != "zyg2013" {
		t.Fatalf("摘要存档 + 明文提交应通过，sess.ums=%q", sess.ums)
	}
}

// TestFastRegisterThenVerify 注册面板发明文、登录面板发摘要 —— 完整两段链路。
func TestFastRegisterThenVerify(t *testing.T) {
	srv := newLoginTestServer(t)

	sess, _ := captureSession(t, srv)
	srv.Login().handleLogin(sess, 71, registerPayload("bob", "775412699"))
	acc := srv.Accounts["bob"]
	if acc == nil || acc.Password != "775412699" {
		t.Fatalf("注册应原样存明文，得到: %+v", acc)
	}

	sess2, _ := captureSession(t, srv)
	srv.Login().handleLogin(sess2, 60, verifyPayload("bob", authpkg.MD5Hex("775412699")))
	if sess2.ums != "bob" {
		t.Fatalf("注册后应能用同一密码登录，sess.ums=%q", sess2.ums)
	}

	// 已存在账号用注册接口改密码：必须凭据匹配，且不得覆盖原密码。
	sess3, _ := captureSession(t, srv)
	srv.Login().handleLogin(sess3, 71, registerPayload("bob", "other"))
	if got := srv.Accounts["bob"].Password; got != "775412699" {
		t.Fatalf("注册接口不应改写已存在账号的密码，得到 %q", got)
	}
}

// TestPasswordMatches 比对口径的单元表：数字与大小写都要稳。
func TestPasswordMatches(t *testing.T) {
	const pwd = "775412699"
	digest := authpkg.MD5Hex(pwd) // 5bdb9786c8ed8e0598c139840e7c7d51
	if digest != "5bdb9786c8ed8e0598c139840e7c7d51" {
		t.Fatalf("md5(%s)=%s，与真机账号表 zyg2013 的存档值不一致", pwd, digest)
	}

	cases := []struct {
		name   string
		stored string
		given  string
		want   bool
	}{
		{"明文对明文", pwd, pwd, true},
		{"摘要对摘要", digest, digest, true},
		{"明文存档+摘要提交", pwd, digest, true},
		{"摘要存档+明文提交", digest, pwd, true},
		{"摘要大写", pwd, "5BDB9786C8ED8E0598C139840E7C7D51", true},
		{"错误密码", pwd, authpkg.MD5Hex("775412698"), false},
		{"尾部空格不放行", pwd, authpkg.MD5Hex(pwd + " "), false},
		{"空存档", "", digest, false},
		{"空提交", pwd, "", false},
	}
	for _, c := range cases {
		if got := authpkg.PasswordMatches(c.stored, c.given); got != c.want {
			t.Errorf("%s: authpkg.PasswordMatches(%q,%q)=%v，期望 %v", c.name, c.stored, c.given, got, c.want)
		}
	}

	if !authpkg.IsMD5Hex(digest) || authpkg.IsMD5Hex(pwd) || authpkg.IsMD5Hex("zz") {
		t.Errorf("authpkg.IsMD5Hex 口径错误: digest=%v pwd=%v", authpkg.IsMD5Hex(digest), authpkg.IsMD5Hex(pwd))
	}
	if authpkg.CredentialKind(pwd) != "明文" || authpkg.CredentialKind(digest) != "md5摘要" || authpkg.CredentialKind("") != "空" {
		t.Errorf("authpkg.CredentialKind 口径错误")
	}
}
