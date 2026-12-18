package fs2server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// gmBagMax 是测试用 cType 的单堆上限（RW01001 在 item_meta 里 MaxAmount=10）。
const gmBagMax = uint32(10)

// gmBagLoad 读取离线存档（bag 相关测试统一用它校验落盘结果）。
func gmBagLoad(t *testing.T, dir string, uid uint32) *PlayerState {
	t.Helper()
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatalf("读档失败: %v", err)
	}
	st.NormalizeBag()
	return st
}

// gmBagTotalOf 统计某 cType 的总量。
func gmBagTotalOf(st *PlayerState, cType string) uint32 {
	var total uint32
	for _, s := range st.BagStacks {
		if s.CType == cType {
			total += s.Amount
		}
	}
	return total
}

// TestGmBagAddMergesIntoExisting add 优先并入未满同类堆：不新开堆。
func TestGmBagAddMergesIntoExisting(t *testing.T) {
	const uid = uint32(100020)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	// 先加 4 个（开 1 堆），再加 3 个应并入同一堆（4+3=7 < 10）。
	rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100020,"op":"add","cType":"RW01001","amount":4}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("第一次 add 应成功: %d %s", rec.Code, rec.Body.String())
	}
	rec = gmOpsPost(t, mux, "/api/player/bag", `{"uid":100020,"op":"add","cType":"RW01001","amount":3}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("第二次 add 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if got := gmBagTotalOf(st, "RW01001"); got != 7 {
		t.Fatalf("总量应为 7，实得 %d", got)
	}
	if n := len(st.BagStacks); n != 1 {
		t.Fatalf("应只占 1 堆（并入未满堆），实得 %d 堆", n)
	}
}

// TestGmBagAddOpensNewStack 超出单堆上限时开新堆（4+7=11 > 10 → 两堆）。
func TestGmBagAddOpensNewStack(t *testing.T) {
	const uid = uint32(100021)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100021,"op":"add","cType":"RW01001","amount":4}`, true); rec.Code != http.StatusOK {
		t.Fatalf("add 4 应成功: %d %s", rec.Code, rec.Body.String())
	}
	if rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100021,"op":"add","cType":"RW01001","amount":7}`, true); rec.Code != http.StatusOK {
		t.Fatalf("add 7 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if got := gmBagTotalOf(st, "RW01001"); got != 11 {
		t.Fatalf("总量应为 11，实得 %d", got)
	}
	if n := len(st.BagStacks); n != 2 {
		t.Fatalf("应开 2 堆，实得 %d 堆", n)
	}
	for _, s := range st.BagStacks {
		if s.Amount > gmBagMax {
			t.Fatalf("单堆 %d 超上限 %d", s.Amount, gmBagMax)
		}
	}
}

// TestGmBagAddFull 背包满 → 中文错误且状态不变。
func TestGmBagAddFull(t *testing.T) {
	const uid = uint32(100022)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	st := gmBagLoad(t, dir, uid)
	// 用互不相同的 cType 把每个栏位各占一堆，塞到不能再放。
	maxSlots := bagMaxSlots()
	for i := int32(0); i < maxSlots; i++ {
		if err := gmBagAdd(st, fmt.Sprintf("FULL%04d", i), 1); err != nil {
			t.Fatalf("第 %d 次占位不应失败: %v", i, err)
		}
	}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100022,"op":"add","cType":"NEWITEM","amount":1}`, true)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("背包满应报错，实得 %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "背包已满") {
		t.Fatalf("文案应含「背包已满」: %s", rec.Body.String())
	}
	// 状态未被这次失败污染：占位数仍是满。
	re := gmBagLoad(t, dir, uid)
	if used := int32(len(re.BagStacks)); used != maxSlots {
		t.Fatalf("占位数应为 %d，实得 %d", maxSlots, used)
	}
	if got := gmBagTotalOf(re, "NEWITEM"); got != 0 {
		t.Fatalf("NEWITEM 不应写入，实得 %d", got)
	}
}

// TestGmBagRemoveByCType 按 cType+数量 扣，扣到 0 时堆消失。
func TestGmBagRemoveByCType(t *testing.T) {
	const uid = uint32(100023)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100023,"op":"add","cType":"RW01001","amount":5}`, true); rec.Code != http.StatusOK {
		t.Fatalf("预置 add 应成功: %d %s", rec.Code, rec.Body.String())
	}
	// 扣 2 → 剩 3（堆仍在）。
	if rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100023,"op":"remove","cType":"RW01001","amount":2}`, true); rec.Code != http.StatusOK {
		t.Fatalf("remove 2 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if got := gmBagTotalOf(st, "RW01001"); got != 3 {
		t.Fatalf("扣 2 后应为 3，实得 %d", got)
	}
	// 再扣 3 → 堆清空消失。
	if rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100023,"op":"remove","cType":"RW01001","amount":3}`, true); rec.Code != http.StatusOK {
		t.Fatalf("remove 3 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st = gmBagLoad(t, dir, uid)
	if got := gmBagTotalOf(st, "RW01001"); got != 0 {
		t.Fatalf("清空后应为 0，实得 %d", got)
	}
	if n := len(st.BagStacks); n != 0 {
		t.Fatalf("扣空的堆应被删除，实得 %d 堆", n)
	}
	if _, ok := st.Items["RW01001"]; ok {
		t.Fatalf("Items 里不应残留空 cType: %+v", st.Items)
	}
}

// TestGmBagRemoveInsufficient 扣超过持有量 → 报错且不改档。
func TestGmBagRemoveInsufficient(t *testing.T) {
	const uid = uint32(100024)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100024,"op":"add","cType":"RW01001","amount":2}`, true); rec.Code != http.StatusOK {
		t.Fatalf("预置 add 应成功: %d %s", rec.Code, rec.Body.String())
	}
	rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100024,"op":"remove","cType":"RW01001","amount":5}`, true)
	if rec.Code == http.StatusOK {
		t.Fatalf("超量扣减应失败: %s", rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if got := gmBagTotalOf(st, "RW01001"); got != 2 {
		t.Fatalf("失败后数量应保持 2，实得 %d", got)
	}
}

// TestGmBagRemoveByInstId 按 instId 扣减（点哪格删哪格）。
func TestGmBagRemoveByInstId(t *testing.T) {
	const uid = uint32(100025)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线"}
	if err := gmBagAdd(st, "RW01001", 6); err != nil {
		t.Fatal(err)
	}
	instID := st.BagStacks[0].InstID
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"uid":%d,"op":"remove","instId":%d,"amount":6}`, uid, instID)
	if rec := gmOpsPost(t, mux, "/api/player/bag", body, true); rec.Code != http.StatusOK {
		t.Fatalf("按 instId 扣空应成功: %d %s", rec.Code, rec.Body.String())
	}
	re := gmBagLoad(t, dir, uid)
	if n := len(re.BagStacks); n != 0 {
		t.Fatalf("按 instId 扣空后堆应删除，实得 %d 堆", n)
	}
}

// TestGmBagSetZeroDeletes set 数量为 0 = 删除该堆。
func TestGmBagSetZeroDeletes(t *testing.T) {
	const uid = uint32(100026)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线"}
	if err := gmBagAdd(st, "RW01001", 5); err != nil {
		t.Fatal(err)
	}
	instID := st.BagStacks[0].InstID
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	// 设为 0 → 删除。
	body := fmt.Sprintf(`{"uid":%d,"op":"set","instId":%d,"amount":0}`, uid, instID)
	if rec := gmOpsPost(t, mux, "/api/player/bag", body, true); rec.Code != http.StatusOK {
		t.Fatalf("set 0 应成功: %d %s", rec.Code, rec.Body.String())
	}
	re := gmBagLoad(t, dir, uid)
	if n := len(re.BagStacks); n != 0 {
		t.Fatalf("set 0 后堆应删除，实得 %d 堆", n)
	}
}

// TestGmBagSetAmount set 设定绝对数量（5 → 8）。
func TestGmBagSetAmount(t *testing.T) {
	const uid = uint32(100027)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线"}
	if err := gmBagAdd(st, "RW01001", 5); err != nil {
		t.Fatal(err)
	}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"uid":%d,"op":"set","cType":"RW01001","amount":8}`, uid)
	if rec := gmOpsPost(t, mux, "/api/player/bag", body, true); rec.Code != http.StatusOK {
		t.Fatalf("set 8 应成功: %d %s", rec.Code, rec.Body.String())
	}
	re := gmBagLoad(t, dir, uid)
	if got := gmBagTotalOf(re, "RW01001"); got != 8 {
		t.Fatalf("set 后数量应为 8，实得 %d", got)
	}
}

// TestGmBagOnlinePushesDelta 在线 add → actor 内改内存 + 通过 GmPushBagFn 推增量。
func TestGmBagOnlinePushesDelta(t *testing.T) {
	const uid = uint32(100028)
	st := &PlayerState{UID: uid, Name: "在线"}
	s, mux, _ := gmOpsOnlineFixture(t, uid, st)
	var got GmBagDelta
	s.GmPushBagFn = func(_ *PlayerActor, d GmBagDelta) { got = d }
	if rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100028,"op":"add","cType":"RW01001","amount":4}`, true); rec.Code != http.StatusOK {
		t.Fatalf("在线 add 应成功: %d %s", rec.Code, rec.Body.String())
	}
	if len(got.Add) != 1 || got.Add[0].Amount != 4 {
		t.Fatalf("应推 1 条 365 新增（数量 4），实得 %+v", got)
	}
	if got := gmBagTotalOf(st, "RW01001"); got != 4 {
		t.Fatalf("内存背包应为 4，实得 %d", got)
	}
}

// TestGmBagOnlineUpdatePushesUpd 在线往已有堆加 → 推 366 数量变化（不是 365 新增）。
func TestGmBagOnlineUpdatePushesUpd(t *testing.T) {
	const uid = uint32(100029)
	st := &PlayerState{UID: uid, Name: "在线"}
	s, mux, _ := gmOpsOnlineFixture(t, uid, st)
	if err := gmBagAdd(st, "RW01001", 4); err != nil {
		t.Fatal(err)
	}
	var got GmBagDelta
	s.GmPushBagFn = func(_ *PlayerActor, d GmBagDelta) { got = d }
	if rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100029,"op":"add","cType":"RW01001","amount":3}`, true); rec.Code != http.StatusOK {
		t.Fatalf("在线 add 应成功: %d %s", rec.Code, rec.Body.String())
	}
	if len(got.Upd) != 1 || got.Upd[0].Amount != 7 {
		t.Fatalf("应推 1 条 366 数量变化（7），实得 %+v", got)
	}
	if len(got.Add) != 0 {
		t.Fatalf("并入已有堆不应产生 365 新增: %+v", got)
	}
}

// TestGmBagOnlineRemovePushesDel 在线扣空 → 推 367 删除。
func TestGmBagOnlineRemovePushesDel(t *testing.T) {
	const uid = uint32(100030)
	st := &PlayerState{UID: uid, Name: "在线"}
	s, mux, _ := gmOpsOnlineFixture(t, uid, st)
	if err := gmBagAdd(st, "RW01001", 5); err != nil {
		t.Fatal(err)
	}
	var got GmBagDelta
	s.GmPushBagFn = func(_ *PlayerActor, d GmBagDelta) { got = d }
	if rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100030,"op":"remove","cType":"RW01001","amount":5}`, true); rec.Code != http.StatusOK {
		t.Fatalf("在线 remove 应成功: %d %s", rec.Code, rec.Body.String())
	}
	if len(got.Del) != 1 {
		t.Fatalf("扣空应推 1 条 367 删除，实得 %+v", got)
	}
}

// TestGmBagBadRequests 参数非法 → 400。
func TestGmBagBadRequests(t *testing.T) {
	_, mux, _ := gmOpsFixture(t)
	cases := []struct {
		name string
		body string
	}{
		{"缺 uid", `{"op":"add","cType":"RW01001","amount":1}`},
		{"未知 op", `{"uid":1,"op":"frobnicate","cType":"RW01001","amount":1}`},
		{"add 缺 cType", `{"uid":1,"op":"add","amount":1}`},
		{"add 零数量", `{"uid":1,"op":"add","cType":"RW01001","amount":0}`},
		{"remove 缺 cType 且缺 instId", `{"uid":1,"op":"remove","amount":1}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := gmOpsPost(t, mux, "/api/player/bag", c.body, true)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实得 %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

// TestGmBagNoTarget 离线且角色不存在 → 错误文案。
func TestGmBagNoTarget(t *testing.T) {
	_, mux, _ := gmOpsFixture(t)
	rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":999999,"op":"add","cType":"RW01001","amount":1}`, true)
	if rec.Code == http.StatusOK {
		t.Fatalf("角色不存在应报错: %s", rec.Body.String())
	}
}

// TestGmBagDropLegacyEquipInstance 旧装备实例可按 instId 强制删除（清重复实例）。
func TestGmBagDropLegacyEquipInstance(t *testing.T) {
	const uid = uint32(100040)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线", EquipState: EquipState{LegacyEquipInstances: map[uint32]LegacyEquipInst{
		200: {ID: 200, Type: "BT13702", Bag: 1, Pos: 1},
		201: {ID: 201, Type: "BT13702", Bag: 1, Pos: 2},
	}}}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100040,"op":"drop","instId":200,"cType":"BT13702"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("drop 旧装备应成功: %d %s", rec.Code, rec.Body.String())
	}
	if res := gmOpsDecode(t, rec); !res.OK {
		t.Fatalf("响应应 ok: %+v", res)
	}
	re := gmBagLoad(t, dir, uid)
	if _, ok := re.LegacyEquipInstances[200]; ok {
		t.Fatal("实例 200 应已删除")
	}
	if _, ok := re.LegacyEquipInstances[201]; !ok {
		t.Fatal("实例 201 不应被误删")
	}
	if _, used := re.SlotIndex[1]; used {
		t.Fatal("实例 200 的栏位应释放")
	}
}

// TestGmBagDropNewEquipInstance 新装备实例同样可删。
func TestGmBagDropNewEquipInstance(t *testing.T) {
	const uid = uint32(100041)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线", EquipState: EquipState{EquipInstances: map[uint32]EquipInst{
		300: {ID: 300, Type: "GEA1101", Bag: 1, Pos: 3},
	}}}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100041,"op":"drop","instId":300,"cType":"GEA1101"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("drop 新装备应成功: %d %s", rec.Code, rec.Body.String())
	}
	re := gmBagLoad(t, dir, uid)
	if _, ok := re.EquipInstances[300]; ok {
		t.Fatal("新装备实例应已删除")
	}
	if _, used := re.SlotIndex[3]; used {
		t.Fatal("新装备栏位应释放")
	}
}

// TestGmBagDropMissingInstance 不存在的 instId → 400（不是 500）。
func TestGmBagDropMissingInstance(t *testing.T) {
	const uid = uint32(100042)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100042,"op":"drop","instId":999}`, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("不存在实例应 400，实得 %d %s", rec.Code, rec.Body.String())
	}
}

// TestGmBagOnlineDropLegacyPushesDel 在线删旧装备实例 → 补推 367（DiffBag 看不到实例表）。
func TestGmBagOnlineDropLegacyPushesDel(t *testing.T) {
	const uid = uint32(100043)
	st := &PlayerState{UID: uid, Name: "在线", EquipState: EquipState{LegacyEquipInstances: map[uint32]LegacyEquipInst{
		200: {ID: 200, Type: "BT13702", Bag: 1, Pos: 1},
	}}}
	s, mux, _ := gmOpsOnlineFixture(t, uid, st)
	var got GmBagDelta
	s.GmPushBagFn = func(_ *PlayerActor, d GmBagDelta) { got = d }
	rec := gmOpsPost(t, mux, "/api/player/bag", `{"uid":100043,"op":"drop","instId":200,"cType":"BT13702"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("在线 drop 应成功: %d %s", rec.Code, rec.Body.String())
	}
	if len(got.Del) != 1 || got.Del[0] != 200 {
		t.Fatalf("应补推 367 inst=200，实得 %+v", got)
	}
}
