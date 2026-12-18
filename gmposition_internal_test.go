package fs2server

import (
	"net/http"
	"strings"
	"testing"
)

// gmPosOnlineFixture 建一个在线角色 + 关掉 NPC 推送（传送会跑完整 reenterScene 重建，
// 不关 NPC 推送会灌几百帧拖慢测试）。
func gmPosOnlineFixture(t *testing.T, uid uint32, st *PlayerState) (*Server, *http.ServeMux, string) {
	t.Helper()
	s, mux, dir := gmOpsOnlineFixture(t, uid, st)
	s.DisableNPCPush = true
	return s, mux, dir
}

// TestGmPositionOnline 在线传送：SceneID/PosX/PosY 已改（走 actor 同步重建）。
func TestGmPositionOnline(t *testing.T) {
	const uid = uint32(100040)
	st := &PlayerState{UID: uid, Name: "在线", SceneState: SceneState{SceneID: 1001, PosX: 100, PosY: 100}}
	_, mux, dir := gmPosOnlineFixture(t, uid, st)

	body := `{"uid":100040,"op":"teleport","scene":1002,"x":483,"y":330}`
	rec := gmOpsPost(t, mux, "/api/player/position", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	res := gmOpsDecode(t, rec)
	if !res.OK {
		t.Fatalf("应成功: %+v", res)
	}
	if !strings.Contains(res.Detail, "online") {
		t.Fatalf("应标注在线路径: %+v", res)
	}
	// 内存态已改（actor 内同步写）。
	if st.SceneID != 1002 || st.PosX != 483 || st.PosY != 330 {
		t.Fatalf("内存坐标未改: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
	// 存档也已落盘（applySceneReenter 内 saveCoord + GmApply 落盘）。
	saved, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	saved.Normalize()
	if saved.SceneID != 1002 || saved.PosX != 483 || saved.PosY != 330 {
		t.Fatalf("存档坐标未改: scene=%d pos=(%d,%d)", saved.SceneID, saved.PosX, saved.PosY)
	}
}

// TestGmPositionOfflineRejected 离线角色没有场景概念 → 拒绝（400，要求在线）。
func TestGmPositionOfflineRejected(t *testing.T) {
	const uid = uint32(100041)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线", SceneState: SceneState{SceneID: 1001}}); err != nil {
		t.Fatal(err)
	}
	rec := gmOpsPost(t, mux, "/api/player/position", `{"uid":100041,"scene":1002,"x":10,"y":10}`, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("应 400，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "要求角色在线") {
		t.Fatalf("文案应含「要求角色在线」: %s", rec.Body.String())
	}
	// 存档未被改。
	if st, _ := LoadPlayer(dir, uid); st.SceneID != 1001 {
		t.Fatalf("离线传送不应改档: scene=%d", st.SceneID)
	}
}

// TestGmPositionBattleRejected 战斗中传送 → 409（完全只读边界）。
func TestGmPositionBattleRejected(t *testing.T) {
	const uid = uint32(100042)
	st := &PlayerState{UID: uid, Name: "战斗中", SceneState: SceneState{SceneID: 1001, PosX: 1, PosY: 1}}
	s, mux, _ := gmPosOnlineFixture(t, uid, st)
	s.registerBattle(uid, &BattleState{Active: true})

	rec := gmOpsPost(t, mux, "/api/player/position", `{"uid":100042,"scene":1002,"x":10,"y":10}`, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("应 409，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "战斗中") {
		t.Fatalf("文案应含「战斗中」: %s", rec.Body.String())
	}
	// 战斗守卫拦在改动之前，坐标不变。
	if st.SceneID != 1001 || st.PosX != 1 || st.PosY != 1 {
		t.Fatalf("战斗中不应改坐标: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
}

// TestGmPositionBadRequests 参数非法 → 400。
func TestGmPositionBadRequests(t *testing.T) {
	_, mux, _ := gmOpsFixture(t)
	cases := []struct {
		name string
		body string
	}{
		{"缺 uid", `{"scene":1002,"x":1,"y":1}`},
		{"scene 为 0", `{"uid":1,"scene":0,"x":1,"y":1}`},
		{"x 负", `{"uid":1,"scene":1002,"x":-1,"y":1}`},
		{"y 超界", `{"uid":1,"scene":1002,"x":1,"y":999999}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := gmOpsPost(t, mux, "/api/player/position", c.body, true)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实得 %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
