package fs2server

// gmplayer_internal_test.go —— 角色全字段详情断言。
//
// 详情页是 GM 排障的主要入口：一页看全（等级/属性/背包/宠物/技能/法宝/内丹/
// 心法/飞行器/家园/任务/邮件）。这里钉住"每个分区都有数据"，避免加字段后漏填。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestBuildGmPlayerDetailFillsSections 各分区字段都被填充。
func TestBuildGmPlayerDetailFillsSections(t *testing.T) {
	st := &PlayerState{
		UID:     100003,
		Name:    "重明",
		Level:   50,
		Yuanbao: 100,
		Exp:     500,
		Attrs:   map[string]uint64{"iAttack": 812},
		BagState: BagState{
			BagSize:   36,
			BagStacks: []BagStack{{InstID: 1, CType: "YP01003", Amount: 2, Slot: 1}},
			// 宝石与装备实例同样占背包格，详情页必须一并列出（早先漏了会误判物品丢失）。
			GemItems: map[uint32]string{3: "BS01010"},
			GemSlots: map[uint32]int32{3: 5},
		},
		EquipState:  EquipState{EquipInstances: map[uint32]EquipInst{4: {ID: 4, Type: "GEA1101", Bag: 1, Pos: 7}}},
		Skills:      []uint32{11101},
		SummonState: SummonState{Summons: []SummonInstance{{SummonID: 1, TypeID: 11011, Grade: 10, Name: "刺灵", Exp: 30}}},
		FabaoState:  FabaoState{FabaoList: []FabaoInstance{{FabaoID: 2, TypeID: 1001, Name: "乾坤圈", Grade: 3}}},
		NeidanState: NeidanState{NeidanPack: []NeidanSlot{{ID: 5, TypeID: 2001, Level: 2}}},
		Xinfa:       XinfaState{Levels: map[uint32]uint32{10001: 3}},
		Home:        HomeData{Grade: 5, Lingqi: 88},
		Mailbox:     []MailItem{{MailID: 9, Subject: "补偿", Attach: []MailAttach{{CType: "YP01003", Name: "谷神丸", Amount: 1}}}},
	}
	d := BuildGmPlayerDetail(st, true)
	if d.UID != 100003 || d.Name != "重明" || !d.Online {
		t.Fatalf("基础字段不符: %+v", d)
	}
	if d.Attrs["iAttack"] != 812 {
		t.Fatalf("attrs 不符: %+v", d.Attrs)
	}
	// 背包 3 项：普通堆(格1) + 宝石(格5) + 装备(格7)，按格升序。
	if len(d.Bag) != 3 {
		t.Fatalf("背包应含普通堆+宝石+装备共 3 项，实得 %d: %+v", len(d.Bag), d.Bag)
	}
	for i, want := range []struct {
		slot int32
		kind string
	}{{1, "stack"}, {5, "gem"}, {7, "equip"}} {
		if d.Bag[i].Slot != want.slot || d.Bag[i].Kind != want.kind {
			t.Fatalf("第 %d 项应为 slot=%d kind=%s，实得 %+v", i, want.slot, want.kind, d.Bag[i])
		}
		if d.Bag[i].Name == "" {
			t.Fatalf("第 %d 项缺名字: %+v", i, d.Bag[i])
		}
	}
	if len(d.Pets) != 1 || d.Pets[0].Name != "刺灵" {
		t.Fatalf("宠物不符: %+v", d.Pets)
	}
	if len(d.Fabao) != 1 || d.Fabao[0].Name != "乾坤圈" {
		t.Fatalf("法宝不符: %+v", d.Fabao)
	}
	if len(d.Neidan) != 1 || d.Neidan[0].Level != 2 {
		t.Fatalf("内丹不符: %+v", d.Neidan)
	}
	if d.Xinfa[10001] != 3 {
		t.Fatalf("心法不符: %+v", d.Xinfa)
	}
	if d.Home.Grade != 5 || d.Home.Lingqi != 88 {
		t.Fatalf("家园不符: %+v", d.Home)
	}
	if d.MailCount != 1 || len(d.Mail) != 1 || d.Mail[0].Subject != "补偿" {
		t.Fatalf("邮件不符: %+v", d.Mail)
	}
}

// TestGmPlayerDetailEndpoint 走真实路由取详情，并校验 JSON 可解码。
func TestGmPlayerDetailEndpoint(t *testing.T) {
	s, mux, dir := gmHTTPFixture(t)
	const uid = uint32(100003)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线详情", Level: 7}); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, gmAuthedReq(http.MethodGet, "/api/player?uid=100003", ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var d GmPlayerDetail
	if err := json.Unmarshal(rr.Body.Bytes(), &d); err != nil {
		t.Fatalf("json: %v", err)
	}
	if d.Name != "离线详情" || d.Level != 7 || d.Online {
		t.Fatalf("详情不符: %+v", d)
	}
	_ = s
}

// TestGmPlayerDetailBadUID uid 缺失/非法 → 400。
func TestGmPlayerDetailBadUID(t *testing.T) {
	_, mux, _ := gmHTTPFixture(t)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, gmAuthedReq(http.MethodGet, "/api/player?uid=abc", ""))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status=%d want 400", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "uid") {
		t.Fatalf("错误信息应提到 uid: %s", rr.Body.String())
	}
}

// TestGmPlayerDetailNotFound 角色不存在 → 404。
func TestGmPlayerDetailNotFound(t *testing.T) {
	_, mux, _ := gmHTTPFixture(t)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, gmAuthedReq(http.MethodGet, "/api/player?uid=999999", ""))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status=%d want 404 body=%s", rr.Code, rr.Body.String())
	}
}
