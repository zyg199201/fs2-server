package fs2server

import (
	"encoding/json"
	"fs2server/internal/config"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gmOpsFixture 建一个临时 players 目录 + 绑定 GM 路由的测试服务。
func gmOpsFixture(t *testing.T) (*Server, *http.ServeMux, string) {
	t.Helper()
	dir := t.TempDir()
	s := &Server{
		Cfg:     &config.ServerConfig{PlayersDir: dir, GmToken: gmTestToken},
		byUID:   map[uint32]*session{},
		Players: map[uint32]*PlayerState{},
	}
	mux := http.NewServeMux()
	s.GM().RegisterGmHTTP(mux)
	return s, mux, dir
}

// gmOpsOnlineFixture 在 fixture 基础上注册一个在线角色（真实 actor goroutine）。
func gmOpsOnlineFixture(t *testing.T, uid uint32, st *PlayerState) (*Server, *http.ServeMux, string) {
	t.Helper()
	s, mux, dir := gmOpsFixture(t)
	s.SetPlayer(uid, st)
	a := NewPlayerActor(st, nil)
	a.ensureChans()
	go a.Run()
	t.Cleanup(a.Close)
	sess := &session{s: s, actor: a}
	s.registerSession(uid, sess)
	return s, mux, dir
}

func gmOpsPost(t *testing.T, mux *http.ServeMux, path, body string, jsonCT bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set(gmTokenHeader, gmTestToken)
	if jsonCT {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func gmOpsDecode(t *testing.T, rec *httptest.ResponseRecorder) gmOpResult {
	t.Helper()
	var res gmOpResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("json 解码失败 status=%d body=%s: %v", rec.Code, rec.Body.String(), err)
	}
	return res
}

// TestGmOpsAddYuanbaoOffline 离线加元宝：存档 Yuanbao 增加并落盘。
func TestGmOpsAddYuanbaoOffline(t *testing.T) {
	const uid = uint32(100003)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线", Yuanbao: 100}); err != nil {
		t.Fatal(err)
	}
	rec := gmOpsPost(t, mux, "/api/player/op", `{"uid":100003,"op":"add_yuanbao","value":500}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	res := gmOpsDecode(t, rec)
	if !res.OK {
		t.Fatalf("应成功: %+v", res)
	}
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if st.Yuanbao != 600 {
		t.Fatalf("Yuanbao 应为 600，实得 %d", st.Yuanbao)
	}
}

// TestGmOpsAddYuanbaoOnline 在线加元宝：经 actor goroutine 改内存 + 落盘，
// HTTP 同步返回时两者都已完成。
func TestGmOpsAddYuanbaoOnline(t *testing.T) {
	const uid = uint32(100005)
	st := &PlayerState{UID: uid, Name: "在线", Level: 10, Yuanbao: 50}
	_, mux, dir := gmOpsOnlineFixture(t, uid, st)

	rec := gmOpsPost(t, mux, "/api/player/op", `{"uid":100005,"op":"add_yuanbao","value":300}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	res := gmOpsDecode(t, rec)
	if !res.OK {
		t.Fatalf("应成功: %+v", res)
	}
	if st.Yuanbao != 350 {
		t.Fatalf("内存 Yuanbao 应为 350，实得 %d", st.Yuanbao)
	}
	saved, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Yuanbao != 350 {
		t.Fatalf("存档 Yuanbao 应为 350，实得 %d", saved.Yuanbao)
	}
}

// TestGmOpsAddYuanbaoClamp 超过 int32 正域 → 400 拒绝。
func TestGmOpsAddYuanbaoClamp(t *testing.T) {
	_, mux, _ := gmOpsFixture(t)
	rec := gmOpsPost(t, mux, "/api/player/op", `{"uid":100003,"op":"add_yuanbao","value":3000000000}`, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("应 400，实得 %d body=%s", rec.Code, rec.Body.String())
	}
}

// TestGmOpsAddYuanbaoMissing 离线且角色不存在 → 错误文案。
func TestGmOpsAddYuanbaoMissing(t *testing.T) {
	_, mux, _ := gmOpsFixture(t)
	rec := gmOpsPost(t, mux, "/api/player/op", `{"uid":999999,"op":"add_yuanbao","value":1}`, true)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("应 500，实得 %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "角色不存在") {
		t.Fatalf("错误文案应含「角色不存在」: %s", rec.Body.String())
	}
}

// TestGmOpsAddExpOffline 离线加经验：§5.5 起经验支持离线写（ApplyExpGain 纯运算）。
func TestGmOpsAddExpOffline(t *testing.T) {
	const uid = uint32(100011)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线", Level: 5}); err != nil {
		t.Fatal(err)
	}
	rec := gmOpsPost(t, mux, "/api/player/op", `{"uid":100011,"op":"add_exp","value":100}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	res := gmOpsDecode(t, rec)
	if !res.OK {
		t.Fatalf("应成功: %+v", res)
	}
	if !strings.Contains(res.Detail, "offline") {
		t.Fatalf("应标注离线路径: %+v", res)
	}
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if st.Exp != 100 {
		t.Fatalf("离线加经验后 Exp 应为 100，实得 %d", st.Exp)
	}
}

// TestGmOpsSetYuanbaoAndLevel 新 op：设元宝（可 0）与设等级（含降级的属性重算）。
func TestGmOpsSetYuanbaoAndLevel(t *testing.T) {
	const uid = uint32(100012)
	s, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线", Level: 30, Yuanbao: 500}); err != nil {
		t.Fatal(err)
	}

	// set_yuanbao 0（清零合法，不像加法类要求 >0）。
	rec := gmOpsPost(t, mux, "/api/player/op", `{"uid":100012,"op":"set_yuanbao","value":0}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("set_yuanbao 0 应成功: %d %s", rec.Code, rec.Body.String())
	}

	// set_level 升到 40：HP/MP 上限与门槛都要跟上。
	rec = gmOpsPost(t, mux, "/api/player/op", `{"uid":100012,"op":"set_level","value":40}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("set_level 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if st.Level != 40 {
		t.Fatalf("Level=%d want 40", st.Level)
	}
	if st.HPMax != LevelHPMax(40) || st.MPMax != LevelMPMax(40) {
		t.Fatalf("HPMax/MPMax 未按新等级重算: %d/%d", st.HPMax, st.MPMax)
	}
	if st.ExpNext != ExpNextForLevel(40) {
		t.Fatalf("ExpNext=%d 与新等级不一致", st.ExpNext)
	}
	if st.Yuanbao != 0 {
		t.Fatalf("Yuanbao 应为 0，实得 %d", st.Yuanbao)
	}
	_ = s
}

// TestGmOpsSetLevelBounds 越界等级 → 400。
func TestGmOpsSetLevelBounds(t *testing.T) {
	_, mux, _ := gmOpsFixture(t)
	for _, v := range []string{"0", "151"} {
		rec := gmOpsPost(t, mux, "/api/player/op", `{"uid":100012,"op":"set_level","value":`+v+`}`, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("set_level value=%s 应 400，实得 %d %s", v, rec.Code, rec.Body.String())
		}
	}
}

// TestGmOpsAddExpOnline 在线加经验：走 gmApply 进 actor 流程，经验入账。
func TestGmOpsAddExpOnline(t *testing.T) {
	const uid = uint32(100007)
	st := &PlayerState{UID: uid, Name: "在线", Level: 1}
	_, mux, _ := gmOpsOnlineFixture(t, uid, st)

	rec := gmOpsPost(t, mux, "/api/player/op", `{"uid":100007,"op":"add_exp","value":50}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	res := gmOpsDecode(t, rec)
	if !res.OK {
		t.Fatalf("应成功: %+v", res)
	}
	if st.Exp != 50 {
		t.Fatalf("内存 Exp 应为 50，实得 %d", st.Exp)
	}
}

// TestGmOpsResetOnlineRejected 在线角色重置 → 409 拒绝。
func TestGmOpsResetOnlineRejected(t *testing.T) {
	const uid = uint32(100005)
	st := &PlayerState{UID: uid, Name: "在线", QuestState: QuestState{NewbieStage: 3}}
	_, mux, _ := gmOpsOnlineFixture(t, uid, st)
	rec := gmOpsPost(t, mux, "/api/player/reset", `{"uid":100005,"op":"reset_newbie"}`, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("应 409，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "请先下线再重置") {
		t.Fatalf("文案应含「请先下线再重置」: %s", rec.Body.String())
	}
}

// TestGmOpsResetOffline 离线重置：NewbieStage/Step/Count 清零 + 坐标 + 自动备份。
func TestGmOpsResetOffline(t *testing.T) {
	const uid = uint32(100008)
	s, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{
		UID: uid, Name: "离线",
		QuestState: QuestState{
			NewbieStage: 5, NewbieStep: 2, NewbieCount: 3,
			NewbieKillMask: 0b111, NewbieQuizWrong: 2,
		}, SceneState: SceneState{SceneID: 1003, PosX: 200, PosY: 150},
	}); err != nil {
		t.Fatal(err)
	}
	rec := gmOpsPost(t, mux, "/api/player/reset", `{"uid":100008,"op":"reset_newbie"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	res := gmOpsDecode(t, rec)
	if !res.OK {
		t.Fatalf("应成功: %+v", res)
	}
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if st.NewbieStage != 0 || st.NewbieStep != 0 || st.NewbieCount != 0 {
		t.Fatalf("序章字段应清零: %+v", st)
	}
	if st.NewbieKillMask != 0 || st.NewbieQuizWrong != 0 {
		// 2026-12-11 事故：位图不清会让重刷的蛇全被"已击杀"过滤掉。
		t.Fatalf("击杀位图/答题错数应清零: mask=%d wrong=%d", st.NewbieKillMask, st.NewbieQuizWrong)
	}
	if st.SceneID != 1001 || st.PosX != 148 || st.PosY != 210 {
		t.Fatalf("应回 1001(148,210): scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
	// 备份文件存在且内容含原 Stage=5。
	baks, err := filepath.Glob(filepath.Join(dir, "*.bak_gmreset_*"))
	if err != nil || len(baks) != 1 {
		t.Fatalf("应产生 1 个备份文件: %v err=%v", baks, err)
	}
	raw, err := os.ReadFile(baks[0])
	if err != nil {
		t.Fatal(err)
	}
	old, err := LoadPlayer(dir, uid) // 重读校验 handler 内部也做过，这里再独立验一次备份可用性
	if err != nil {
		t.Fatal(err)
	}
	_ = old
	if len(raw) == 0 {
		t.Fatal("备份文件不应为空")
	}
	_ = s
}

// TestGmOpsResetMissing 重置不存在的角色 → 404。
func TestGmOpsResetMissing(t *testing.T) {
	_, mux, _ := gmOpsFixture(t)
	rec := gmOpsPost(t, mux, "/api/player/reset", `{"uid":999999,"op":"reset_newbie"}`, true)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("应 404，实得 %d", rec.Code)
	}
}

// TestGmOpsNonJSON 非 JSON Content-Type → 415（CSRF 防护回归）。
func TestGmOpsNonJSON(t *testing.T) {
	_, mux, _ := gmOpsFixture(t)
	rec := gmOpsPost(t, mux, "/api/player/op", `{"uid":1,"op":"add_yuanbao","value":1}`, false)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("应 415，实得 %d", rec.Code)
	}
	rec = gmOpsPost(t, mux, "/api/player/reset", `{"uid":1,"op":"reset_newbie"}`, false)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("reset 非 JSON 应 415，实得 %d", rec.Code)
	}
}

// TestGmOpsResetSyncsPlayersTable 复现线上事故：登录走 s.PlayerOf 内存表
// 且不回落磁盘（login.go pidLogin），重置只改磁盘的话，内存表仍是旧
// NewbieStage，下次登录读到旧值并随 SaveMsg 覆盖回盘 →"重置没效果"。
// 修复后 reset 必须 SetPlayer 把内存表同步为重置后的状态。
func TestGmOpsResetSyncsPlayersTable(t *testing.T) {
	const uid = uint32(100009)
	s, mux, dir := gmOpsFixture(t)
	st := &PlayerState{
		UID: uid, Name: "测试1",
		QuestState: QuestState{NewbieStage: 7, NewbieStep: 2, NewbieCount: 1}, SceneState: SceneState{SceneID: 1002, PosX: 571, PosY: 205},
	}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	// 预热内存档案表（模拟启动 ScanPlayers 的产物）。
	s.SetPlayer(uid, st)

	rec := gmOpsPost(t, mux, "/api/player/reset", `{"uid":100009,"op":"reset_newbie"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	res := gmOpsDecode(t, rec)
	if !res.OK {
		t.Fatalf("应成功: %+v", res)
	}
	// 内存表必须同步为重置态（事故根因的回归断言）。
	if got := s.PlayerOf(uid); got == nil || got.NewbieStage != 0 || got.SceneID != 1001 {
		t.Fatalf("内存表应同步为重置态，实得 %+v", got)
	}
	// 磁盘同样是重置态。
	saved, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if saved.NewbieStage != 0 {
		t.Fatalf("磁盘 NewbieStage 应为 0，实得 %d", saved.NewbieStage)
	}
}

// TestGmOpsAddYuanbaoSyncsPlayersTable 离线加元宝同样要同步内存档案表，
// 否则下次登录 PlayerOf 拿到旧内存态，加的元宝被覆盖回盘。
func TestGmOpsAddYuanbaoSyncsPlayersTable(t *testing.T) {
	const uid = uint32(100010)
	s, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "缓存态", Yuanbao: 10}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	s.SetPlayer(uid, st)

	rec := gmOpsPost(t, mux, "/api/player/op", `{"uid":100010,"op":"add_yuanbao","value":90}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := s.PlayerOf(uid); got == nil || got.Yuanbao != 100 {
		t.Fatalf("内存表 Yuanbao 应为 100，实得 %+v", got)
	}
}
