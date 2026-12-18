package fs2server

import (
	neidancfg "fs2server/internal/neidan"
	"net/http"
	"testing"
)

// gmNeidanTypeID 取一个配置里存在的内丹 typeid（配置为空则跳过）。
func gmNeidanTypeID(t *testing.T) uint32 {
	t.Helper()
	types := neidancfg.NeidanTypes()
	if len(types) == 0 {
		t.Skip("neidan 配置为空，跳过")
	}
	return types[0]
}

// TestGmNeidanAdd neidan_add：加一枚内丹，ID 唯一、等级 1、挂在英雄（OwnerID=-1）。
func TestGmNeidanAdd(t *testing.T) {
	const uid = uint32(100090)
	typeID := gmNeidanTypeID(t)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	body := `{"uid":100090,"op":"neidan_add","typeId":` + gmU32(typeID) + `}`
	rec := gmOpsPost(t, mux, "/api/player/neidan", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if len(st.NeidanPack) != 1 {
		t.Fatalf("neidan_add 后应有 1 枚，实得 %d", len(st.NeidanPack))
	}
	n := st.NeidanPack[0]
	if n.ID == 0 || n.TypeID != typeID || n.Level != 1 || n.OwnerID != -1 {
		t.Fatalf("内丹字段不对: %+v", n)
	}
}

// TestGmNeidanRemove neidan_remove：按 ID 移除；不存在 → 400。
func TestGmNeidanRemove(t *testing.T) {
	const uid = uint32(100091)
	typeID := gmNeidanTypeID(t)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线"}
	st.NeidanPack = []NeidanSlot{{ID: 5001, TypeID: typeID, OwnerID: -1, Pos: 1, Level: 3}}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/neidan", `{"uid":100091,"op":"neidan_remove","neidanId":5001}`, true); rec.Code != http.StatusOK {
		t.Fatalf("neidan_remove 应成功: %d %s", rec.Code, rec.Body.String())
	}
	re := gmBagLoad(t, dir, uid)
	if len(re.NeidanPack) != 0 {
		t.Fatalf("移除后应空，实得 %d", len(re.NeidanPack))
	}
	// 再移除 → 400。
	rec := gmOpsPost(t, mux, "/api/player/neidan", `{"uid":100091,"op":"neidan_remove","neidanId":5001}`, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("移除不存在的内丹应 400，实得 %d %s", rec.Code, rec.Body.String())
	}
}

// TestGmXinfaSetLevel set_xinfa_level：设等级；越界钳到上限；未知心法 id → 400。
func TestGmXinfaSetLevel(t *testing.T) {
	const uid = uint32(100092)
	if len(XinfaDefs) == 0 {
		t.Skip("心法配置为空")
	}
	xid := XinfaDefs[0].ID
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	// 设一个超上限的大值 → 应钳到 XinfaMaxLevel（不报错）。
	body := `{"uid":100092,"op":"set_xinfa_level","xinfaId":` + gmU32(xid) + `,"value":999}`
	if rec := gmOpsPost(t, mux, "/api/player/neidan", body, true); rec.Code != http.StatusOK {
		t.Fatalf("set_xinfa_level 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if got := st.Xinfa.Levels[xid]; got != uint32(XinfaMaxLevel) {
		t.Fatalf("等级应钳到上限 %d，实得 %d", XinfaMaxLevel, got)
	}
	// 未知心法 id → 400。
	rec := gmOpsPost(t, mux, "/api/player/neidan", `{"uid":100092,"op":"set_xinfa_level","xinfaId":99999,"value":5}`, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("未知心法 id 应 400，实得 %d %s", rec.Code, rec.Body.String())
	}
}

// TestGmXinfaSetExpAndShengwang set_xinfa_exp / set_shengwang：设值并钳上限。
func TestGmXinfaSetExpAndShengwang(t *testing.T) {
	const uid = uint32(100093)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/neidan", `{"uid":100093,"op":"set_xinfa_exp","value":500}`, true); rec.Code != http.StatusOK {
		t.Fatalf("set_xinfa_exp 应成功: %d %s", rec.Code, rec.Body.String())
	}
	if rec := gmOpsPost(t, mux, "/api/player/neidan", `{"uid":100093,"op":"set_shengwang","value":1234}`, true); rec.Code != http.StatusOK {
		t.Fatalf("set_shengwang 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if st.Xinfa.Exp != 500 {
		t.Fatalf("Exp=%d want 500", st.Xinfa.Exp)
	}
	if st.Xinfa.ShengWang != 1234 {
		t.Fatalf("ShengWang=%d want 1234", st.Xinfa.ShengWang)
	}
	// 声望超上限 → 钳到 XinfaMaxShengWang。
	if rec := gmOpsPost(t, mux, "/api/player/neidan", `{"uid":100093,"op":"set_shengwang","value":99999999}`, true); rec.Code != http.StatusOK {
		t.Fatalf("set_shengwang 超上限应成功(钳制): %d %s", rec.Code, rec.Body.String())
	}
	st = gmBagLoad(t, dir, uid)
	if st.Xinfa.ShengWang != XinfaMaxShengWang {
		t.Fatalf("声望应钳到上限 %d，实得 %d", XinfaMaxShengWang, st.Xinfa.ShengWang)
	}
}

// TestGmNeidanBadRequests 参数非法 → 400。
func TestGmNeidanBadRequests(t *testing.T) {
	const uid = uint32(100094)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		body string
	}{
		{"未知 op", `{"uid":100094,"op":"frobnicate"}`},
		{"neidan_add 缺 typeId", `{"uid":100094,"op":"neidan_add"}`},
		{"neidan_add 未知 typeId", `{"uid":100094,"op":"neidan_add","typeId":999999}`},
		{"set_xinfa_level 缺 xinfaId", `{"uid":100094,"op":"set_xinfa_level","value":5}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := gmOpsPost(t, mux, "/api/player/neidan", c.body, true)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实得 %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
