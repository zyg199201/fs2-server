package fs2server

import (
	fabaocfg "fs2server/internal/fabao"
	"net/http"
	"testing"
)

// gmFabaoTypeID 取一个配置里存在的法宝 typeid（配置为空则跳过）。
func gmFabaoTypeID(t *testing.T) uint32 {
	t.Helper()
	cfgs := fabaocfg.FabaoConfigs()
	if len(cfgs) == 0 {
		t.Skip("fabao 配置为空，跳过需要合法 typeid 的用例")
	}
	return cfgs[0].TypeID
}

// TestGmFabaoGrantOne grant_one：发指定 typeid；重复发不重复（幂等）。
func TestGmFabaoGrantOne(t *testing.T) {
	const uid = uint32(100080)
	typeID := gmFabaoTypeID(t)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	body := `{"uid":100080,"op":"grant_one","typeId":` + gmU32(typeID) + `}`
	rec := gmOpsPost(t, mux, "/api/player/fabao", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if len(st.FabaoList) != 1 {
		t.Fatalf("grant_one 后应有 1 件，实得 %d", len(st.FabaoList))
	}
	if st.FabaoList[0].FabaoID != typeID {
		t.Fatalf("FabaoID 应等于 TypeID %d，实得 %d", typeID, st.FabaoList[0].FabaoID)
	}
	// 重复发同一 typeid → 仍 1 件（幂等）。
	rec = gmOpsPost(t, mux, "/api/player/fabao", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("重复 grant_one 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st = gmBagLoad(t, dir, uid)
	if len(st.FabaoList) != 1 {
		t.Fatalf("重复 grant_one 应幂等，实得 %d 件", len(st.FabaoList))
	}
}

// TestGmFabaoGrantAll grant_all：发全部配置法宝；数量等于配置数；重复发幂等。
func TestGmFabaoGrantAll(t *testing.T) {
	const uid = uint32(100081)
	cfgs := fabaocfg.FabaoConfigs()
	if len(cfgs) == 0 {
		t.Skip("fabao 配置为空")
	}
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/fabao", `{"uid":100081,"op":"grant_all"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("grant_all 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if len(st.FabaoList) != len(cfgs) {
		t.Fatalf("grant_all 后应 %d 件，实得 %d", len(cfgs), len(st.FabaoList))
	}
	// 重复 grant_all → 幂等。
	if rec := gmOpsPost(t, mux, "/api/player/fabao", `{"uid":100081,"op":"grant_all"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("重复 grant_all 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st = gmBagLoad(t, dir, uid)
	if len(st.FabaoList) != len(cfgs) {
		t.Fatalf("重复 grant_all 应幂等，实得 %d 件", len(st.FabaoList))
	}
	// FabaoID 唯一（= TypeID）。
	seen := map[uint32]bool{}
	for _, f := range st.FabaoList {
		if seen[f.FabaoID] {
			t.Fatalf("FabaoID 重复: %d", f.FabaoID)
		}
		seen[f.FabaoID] = true
	}
}

// TestGmFabaoSetGrade set_grade：设指定法宝等级。
func TestGmFabaoSetGrade(t *testing.T) {
	const uid = uint32(100082)
	typeID := gmFabaoTypeID(t)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线"}
	f := NewFabaoInstance(typeID)
	f.FabaoID = typeID
	st.FabaoList = append(st.FabaoList, f)
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	body := `{"uid":100082,"op":"set_grade","typeId":` + gmU32(typeID) + `,"value":10}`
	rec := gmOpsPost(t, mux, "/api/player/fabao", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	re := gmBagLoad(t, dir, uid)
	found := false
	for _, f := range re.FabaoList {
		if f.FabaoID == typeID {
			found = true
			if f.Grade != 10 {
				t.Fatalf("Grade=%d want 10", f.Grade)
			}
		}
	}
	if !found {
		t.Fatalf("未找到法宝 %d", typeID)
	}
}

// TestGmFabaoOnlineGrantOne 在线 grant_one：走 actor 改内存。
func TestGmFabaoOnlineGrantOne(t *testing.T) {
	const uid = uint32(100083)
	typeID := gmFabaoTypeID(t)
	st := &PlayerState{UID: uid, Name: "在线"}
	_, mux, _ := gmOpsOnlineFixture(t, uid, st)
	body := `{"uid":100083,"op":"grant_one","typeId":` + gmU32(typeID) + `}`
	rec := gmOpsPost(t, mux, "/api/player/fabao", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(st.FabaoList) != 1 || st.FabaoList[0].FabaoID != typeID {
		t.Fatalf("在线 grant_one 未生效: %+v", st.FabaoList)
	}
}

// TestGmFabaoBadRequests 参数非法 → 400。
func TestGmFabaoBadRequests(t *testing.T) {
	const uid = uint32(100084)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		body string
	}{
		{"未知 op", `{"uid":100084,"op":"frobnicate"}`},
		{"grant_one 缺 typeId", `{"uid":100084,"op":"grant_one"}`},
		{"grant_one 未知 typeId", `{"uid":100084,"op":"grant_one","typeId":999999}`},
		{"set_grade 缺 typeId", `{"uid":100084,"op":"set_grade","value":5}`},
		{"set_grade 法宝不存在", `{"uid":100084,"op":"set_grade","typeId":999999,"value":5}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := gmOpsPost(t, mux, "/api/player/fabao", c.body, true)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实得 %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
