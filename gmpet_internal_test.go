package fs2server

import (
	"fmt"
	summonpkg "fs2server/internal/summon"
	"net/http"
	"testing"
)

// gmU32 把 uint32 转成十进制字符串（拼请求体用）。
func gmU32(v uint32) string { return fmt.Sprintf("%d", v) }

// gmPetFind 按 SummonID 取灵兽（测试辅助）。
func gmPetFind(st *PlayerState, id uint32) *SummonInstance {
	for i := range st.Summons {
		if st.Summons[i].SummonID == id {
			return &st.Summons[i]
		}
	}
	return nil
}

// gmPetTypeID 取一个配置里存在的灵兽 typeid（配置为空则跳过依赖用例）。
func gmPetTypeID(t *testing.T) uint32 {
	t.Helper()
	ids := summonpkg.SummonTypeIDs("", 0, 0)
	if len(ids) == 0 {
		t.Skip("summon 配置为空，跳过需要合法 typeid 的用例")
	}
	return ids[0]
}

// gmPetFixture 建一个带一只灵兽的离线角色，返回 sid。
// sid 必须 ≥100：Normalize 会把 <100 的"旧建号 id"重排成 UID*100+i+1，
// 用 ≥100 的 id 视为显式分配、不迁移，测试才能按固定 id 断言。
func gmPetFixture(t *testing.T, uid uint32) (*Server, *http.ServeMux, string, uint32) {
	t.Helper()
	s, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线"}
	const sid = uint32(9001)
	su := NewSummonInstance(sid, gmPetTypeID(t))
	st.Summons = append(st.Summons, su)
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	return s, mux, dir, sid
}

// TestGmPetSetLevel 离线设等级：Grade 变、境界随之派生、属性重算。
func TestGmPetSetLevel(t *testing.T) {
	const uid = uint32(100060)
	_, mux, dir, sid := gmPetFixture(t, uid)
	body := `{"uid":100060,"summonId":` + gmU32(sid) + `,"op":"set_level","value":50}`
	rec := gmOpsPost(t, mux, "/api/player/pet", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	su := gmPetFind(st, sid)
	if su == nil {
		t.Fatal("灵兽丢失")
	}
	if su.Grade != 50 {
		t.Fatalf("Grade=%d want 50", su.Grade)
	}
	if su.Jingjie != SummonJingjieByGrade(50) {
		t.Fatalf("境界未按新等级派生: %d want %d", su.Jingjie, SummonJingjieByGrade(50))
	}
	if su.MaxHP == 0 {
		t.Fatal("属性未重算（MaxHP=0）")
	}
}

// TestGmPetSetLevelBounds 越界等级 → 400。
func TestGmPetSetLevelBounds(t *testing.T) {
	const uid = uint32(100061)
	_, mux, _, sid := gmPetFixture(t, uid)
	for _, v := range []string{"0", "121"} {
		body := `{"uid":100061,"summonId":` + gmU32(sid) + `,"op":"set_level","value":` + v + `}`
		rec := gmOpsPost(t, mux, "/api/player/pet", body, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("set_level value=%s 应 400，实得 %d %s", v, rec.Code, rec.Body.String())
		}
	}
}

// TestGmPetAddExp 离线加经验：等级上升（SummonGainExp 连升）。
func TestGmPetAddExp(t *testing.T) {
	const uid = uint32(100062)
	_, mux, dir, sid := gmPetFixture(t, uid)
	// 从 1 级加一大笔经验，应连升若干级。
	body := `{"uid":100062,"summonId":` + gmU32(sid) + `,"op":"add_exp","value":100000}`
	rec := gmOpsPost(t, mux, "/api/player/pet", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	su := gmPetFind(st, sid)
	if su.Grade <= 1 {
		t.Fatalf("加经验后应升级，Grade=%d", su.Grade)
	}
}

// TestGmPetSetJingjie 设境界：等级跳到该境界起始级，境界随之吻合。
func TestGmPetSetJingjie(t *testing.T) {
	const uid = uint32(100063)
	_, mux, dir, sid := gmPetFixture(t, uid)
	body := `{"uid":100063,"summonId":` + gmU32(sid) + `,"op":"set_jingjie","value":3}`
	rec := gmOpsPost(t, mux, "/api/player/pet", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	su := gmPetFind(st, sid)
	if su.Jingjie != 3 {
		t.Fatalf("境界=%d want 3", su.Jingjie)
	}
	if su.Grade != SummonGradeByJingjie(3) {
		t.Fatalf("等级应跳到境界 3 起始级 %d，实得 %d", SummonGradeByJingjie(3), su.Grade)
	}
}

// TestGmPetSetGrow 设品质档 1..4；越界 400。
func TestGmPetSetGrow(t *testing.T) {
	const uid = uint32(100064)
	_, mux, dir, sid := gmPetFixture(t, uid)
	body := `{"uid":100064,"summonId":` + gmU32(sid) + `,"op":"set_grow","value":3}`
	rec := gmOpsPost(t, mux, "/api/player/pet", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if got := gmPetFind(st, sid).Grow; got != 3 {
		t.Fatalf("Grow=%d want 3", got)
	}
	// 越界。
	for _, v := range []string{"0", "5"} {
		body := `{"uid":100064,"summonId":` + gmU32(sid) + `,"op":"set_grow","value":` + v + `}`
		rec := gmOpsPost(t, mux, "/api/player/pet", body, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("set_grow value=%s 应 400，实得 %d", v, rec.Code)
		}
	}
}

// TestGmPetGrant 发一只新灵兽：数量 +1、SummonID 唯一。
func TestGmPetGrant(t *testing.T) {
	const uid = uint32(100065)
	typeID := gmPetTypeID(t)
	_, mux, dir, _ := gmPetFixture(t, uid)
	body := `{"uid":100065,"op":"grant","typeId":` + gmU32(typeID) + `}`
	rec := gmOpsPost(t, mux, "/api/player/pet", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if len(st.Summons) != 2 {
		t.Fatalf("grant 后应有 2 只，实得 %d", len(st.Summons))
	}
	ids := map[uint32]bool{}
	for _, s := range st.Summons {
		if ids[s.SummonID] {
			t.Fatalf("SummonID 重复: %d", s.SummonID)
		}
		ids[s.SummonID] = true
	}
}

// TestGmPetOnlineSetLevel 在线设等级：走 actor 改内存。
func TestGmPetOnlineSetLevel(t *testing.T) {
	const uid = uint32(100066)
	const sid = uint32(9001) // ≥100，避开 Normalize 的旧 id 重排
	st := &PlayerState{UID: uid, Name: "在线"}
	su := NewSummonInstance(sid, gmPetTypeID(t))
	st.Summons = append(st.Summons, su)
	_, mux, _ := gmOpsOnlineFixture(t, uid, st)

	body := `{"uid":100066,"summonId":` + gmU32(sid) + `,"op":"set_level","value":30}`
	rec := gmOpsPost(t, mux, "/api/player/pet", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	got := gmPetFind(st, sid)
	if got == nil || got.Grade != 30 {
		t.Fatalf("在线设等级未生效: %+v", got)
	}
}

// TestGmPetBadRequests 参数非法 → 400（缺 summonId / 未知 op / grant 缺 typeId / 灵兽不存在）。
func TestGmPetBadRequests(t *testing.T) {
	const uid = uint32(100067)
	_, mux, _, sid := gmPetFixture(t, uid)
	cases := []struct {
		name string
		body string
	}{
		{"未知 op", `{"uid":100067,"summonId":` + gmU32(sid) + `,"op":"frobnicate"}`},
		{"缺 summonId", `{"uid":100067,"op":"set_level","value":10}`},
		{"灵兽不存在", `{"uid":100067,"summonId":999999,"op":"set_level","value":10}`},
		{"grant 缺 typeId", `{"uid":100067,"op":"grant"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := gmOpsPost(t, mux, "/api/player/pet", c.body, true)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实得 %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
