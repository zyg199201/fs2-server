package handlers

// gem_ops_internal_test.go —— 结晶/批量结晶/切换属性/焕彩协议与会话。

import (
	proto "fs2server/internal/protocol"
	"strings"
	"testing"

	"fs2server"
)

func newGemOpFixture(t *testing.T) (*fs2server.PlayerActor, *proto.RpcConfig, func(name string) int) {
	t.Helper()
	a, cfg := newGemFixture(t)
	a.State.Cash = 100000
	a.State.Items["ZH00118"] = 1000
	a.State.ItemInst["ZH00118"] = 900
	a.State.GemItems = map[uint32]string{1: "BS11010"}
	a.State.GemAttrs = map[uint32]fs2server.GemAttr{1: {AttrID: "attack", Quality: 100}}
	a.State.GemSlots = map[uint32]int32{1: 1}
	pid := func(name string) int {
		if fi := cfg.ByName(name); fi != nil {
			return fi.ID
		}
		return 0
	}
	return a, cfg, pid
}

func TestGemRimeFlow(t *testing.T) {
	a, cfg, pid := newGemOpFixture(t)
	cashBefore := a.State.Cash
	runeBefore := a.State.Items["ZH00118"]
	if !handleGemRime(a.State, a, []interface{}{int32(1), int32(0)}, cfg) {
		t.Fatal("结晶应成功")
	}
	if len(a.State.GemSessions) != 1 {
		t.Fatalf("应生成 1 个会话: %v", a.State.GemSessions)
	}
	var sessionID uint32
	for id := range a.State.GemSessions {
		sessionID = id
	}
	if a.State.Cash != cashBefore-1 {
		t.Fatalf("结晶铜钱=%d want %d", a.State.Cash, cashBefore-1)
	}
	if a.State.Items["ZH00118"] != runeBefore-3 {
		t.Fatalf("结晶符文=%d want %d", a.State.Items["ZH00118"], runeBefore-3)
	}
	if pids := drainPIDs(a); !hasPID(pids, pid(fnClientGemRimeAttr)) {
		t.Fatalf("结晶应发 1129: %v", pids)
	}
	if !handleGemRimeConfirm(a.State, a, []interface{}{int32(sessionID)}, cfg) {
		t.Fatal("结晶确认应成功")
	}
	got := a.State.GemAttrs[1]
	if got.AttrID != "attack" {
		t.Fatalf("结晶不应改属性种类: %+v", got)
	}
	if got.Quality < 1 || got.Quality > 100 {
		t.Fatalf("极品度越界: %d", got.Quality)
	}
	if len(a.State.GemSessions) != 0 {
		t.Fatal("确认后会话应清理")
	}
}

func TestGemMultiRimeSelect(t *testing.T) {
	a, cfg, pid := newGemOpFixture(t)
	if !handleGemRimeMulti(a.State, a, []interface{}{int32(1), int32(0)}, cfg) {
		t.Fatal("批量结晶应成功")
	}
	var session fs2server.GemSession
	for _, s := range a.State.GemSessions {
		session = s
	}
	if len(session.Candidates) != int(fs2server.EquipGrowthRulesTable().Gem.Rime.CandidateCount) {
		t.Fatalf("候选数=%d", len(session.Candidates))
	}
	if pids := drainPIDs(a); !hasPID(pids, pid(fnClientGemRimeMulti)) {
		t.Fatalf("批量结晶应发 1130: %v", pids)
	}
	pick := session.Candidates[0]
	if !handleGemRimeMultiSelect(a.State, a, []interface{}{
		int32(session.ID), int32(1), int32(1), int32(0),
	}, cfg) {
		t.Fatal("批量选择应成功")
	}
	if got := a.State.GemAttrs[1]; got != pick {
		t.Fatalf("批量选择结果=%+v want %+v", got, pick)
	}
}

func TestGemChangeAttrFlow(t *testing.T) {
	a, cfg, pid := newGemOpFixture(t)
	if !handleGemChangeAttr(a.State, a, []interface{}{int32(1)}, cfg) {
		t.Fatal("切换属性应成功")
	}
	var session fs2server.GemSession
	for _, s := range a.State.GemSessions {
		session = s
	}
	if session.New.AttrID == session.Old.AttrID {
		t.Fatalf("切换属性应在池内换一种: %+v", session)
	}
	if pids := drainPIDs(a); !hasPID(pids, pid(fnClientGemChangeAttr)) {
		t.Fatalf("切换属性应发 1123: %v", pids)
	}
	if !handleGemChangeAttrConfirm(a.State, a, []interface{}{int32(session.ID)}, cfg) {
		t.Fatal("切换属性确认应成功")
	}
	if got := a.State.GemAttrs[1]; got.AttrID != session.New.AttrID {
		t.Fatalf("确认后属性=%+v want %+v", got, session.New)
	}
	if pids := drainPIDs(a); !hasPID(pids, pid(fnClientGemRimeAdvSuss)) {
		t.Fatalf("确认应发 1128: %v", pids)
	}
}

func TestGemChangeAttrOldFlow(t *testing.T) {
	a, cfg, _ := newGemOpFixture(t)
	runeBefore := a.State.Items["ZH00118"]
	if !handleGemRimeAdv(a.State, a, []interface{}{int32(1)}, cfg) {
		t.Fatal("高级结晶应成功")
	}
	if a.State.Items["ZH00118"] != runeBefore-120 {
		t.Fatalf("高级结晶符文=%d want %d", a.State.Items["ZH00118"], runeBefore-120)
	}
	var session fs2server.GemSession
	for _, s := range a.State.GemSessions {
		session = s
		if s.Kind != fs2server.GemSessionAdv {
			t.Fatalf("会话类型=%d want Adv", s.Kind)
		}
	}
	if !handleGemRimeAdvConfirm(a.State, a, []interface{}{int32(session.ID)}, cfg) {
		t.Fatal("高级结晶确认应成功")
	}
}

func TestGemReplaceColor(t *testing.T) {
	a, cfg, pid := newGemOpFixture(t)
	if !handleGemReplaceColor(a.State, a, []interface{}{int32(1)}, cfg) {
		t.Fatal("焕彩应成功")
	}
	if got := a.State.GemItems[1]; got == "BS11010" {
		t.Fatalf("焕彩后颜色应变化: %s", got)
	}
	gotType := a.State.GemItems[1]
	gotAttr := a.State.GemAttrs[1]
	if gotAttr.AttrID == "" || !fs2server.GemAttrPoolContains(gotType, gotAttr.AttrID) {
		t.Fatalf("焕彩后属性 %s 不在 %s 的属性池内", gotAttr.AttrID, gotType)
	}
	if gotAttr.Quality != 100 {
		t.Fatalf("焕彩应保留极品度 100，实际 %d", gotAttr.Quality)
	}
	if pids := drainPIDs(a); !hasPID(pids, pid(fnClientGemReplaceColor)) {
		t.Fatalf("焕彩应发 1126: %v", pids)
	}
}

func TestGemSessionInvalid(t *testing.T) {
	a, cfg, _ := newGemOpFixture(t)
	if handleGemRimeConfirm(a.State, a, []interface{}{int32(9999)}, cfg) {
		t.Fatal("不存在的会话不应确认成功")
	}
	if handleGemChangeAttrConfirm(a.State, a, []interface{}{int32(9999)}, cfg) {
		t.Fatal("不存在的会话不应确认成功")
	}
}

func TestGemNewTextGoldAtFullQuality(t *testing.T) {
	full := gemNewText("BS11011", fs2server.GemAttr{AttrID: "attack", Quality: 100}, false)
	if !strings.Contains(full, "#cFFD700") || !strings.Contains(full, "极品度 100%") {
		t.Fatalf("满极品度应为金色: %q", full)
	}
	normal := gemNewText("BS11011", fs2server.GemAttr{AttrID: "attack", Quality: 77}, false)
	if !strings.Contains(normal, "#cBF5FFF") {
		t.Fatalf("76-99%% 应为紫色: %q", normal)
	}
	blue := gemNewText("BS11011", fs2server.GemAttr{AttrID: "attack", Quality: 40}, false)
	if !strings.Contains(blue, "#c66CCFF") {
		t.Fatalf("26-50%% 应为蓝色: %q", blue)
	}
	green := gemNewText("BS11011", fs2server.GemAttr{AttrID: "attack", Quality: 60}, false)
	if !strings.Contains(green, "#c33CC66") {
		t.Fatalf("51-75%% 应为绿色: %q", green)
	}
	white := gemNewText("BS11011", fs2server.GemAttr{AttrID: "attack", Quality: 10}, false)
	if !strings.Contains(white, "#cFFFFFF") {
		t.Fatalf("0-25%% 应为白色: %q", white)
	}
	oldFull := gemOldText("BS11011", fs2server.GemAttr{AttrID: "attack", Quality: 100}, false)
	if !strings.Contains(oldFull, "#cFFD700") {
		t.Fatalf("原有属性满极品度应为金色: %q", oldFull)
	}
	oldNormal := gemOldText("BS11011", fs2server.GemAttr{AttrID: "attack", Quality: 77}, false)
	if !strings.Contains(oldNormal, "#cBF5FFF") {
		t.Fatalf("原有属性 76-99%% 应为紫色: %q", oldNormal)
	}
	wrapped := gemNewText("BS11011", fs2server.GemAttr{AttrID: "attack", Quality: 77}, true)
	if !strings.Contains(wrapped, "#r（极品度") {
		t.Fatalf("切换属性面板极品度应换行: %q", wrapped)
	}
}

func TestGemRimeRejectWhenNoRune(t *testing.T) {
	a, cfg, _ := newGemOpFixture(t)
	a.State.Items["ZH00118"] = 2
	if handleGemRime(a.State, a, []interface{}{int32(1), int32(0)}, cfg) {
		t.Fatal("符文不足不应结晶成功")
	}
	if len(a.State.GemSessions) != 0 {
		t.Fatal("失败不应创建会话")
	}
}
