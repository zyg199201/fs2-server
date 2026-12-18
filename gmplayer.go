package fs2server

import (
	itembag "fs2server/internal/bag"
	"net/http"
	"sort"
	"strconv"
)

// gmplayer.go —— 角色全字段详情（GET /api/player?uid=）。
//
// 只读聚合：把 PlayerState 的各个分区摊平成一份 JSON 给 GM 页面。
// 在线角色必须走 GmSnapshot（actor 内深拷贝），否则 HTTP goroutine 直接读
// Attrs/BagStacks/Mailbox 会与 actor 写入并发、触发 fatal error。

// GmBagSlot 是背包里的一堆/一件。
//
// Kind：stack=普通可叠加物品、gem=宝石实例、equip=装备实例。三者都占格，
// 详情页必须都展出来，否则 GM 会误判"物品丢了"。
type GmBagSlot struct {
	Slot   int32  `json:"slot"`
	Kind   string `json:"kind"`
	CType  string `json:"cType"`
	Name   string `json:"name"`
	Amount uint32 `json:"amount"`
	InstID uint32 `json:"instId"`
}

// GmPet 是一只灵兽。
type GmPet struct {
	SummonID uint32 `json:"summonId"`
	TypeID   uint32 `json:"typeId"`
	Name     string `json:"name"`
	Grade    uint32 `json:"grade"`
	Grow     uint32 `json:"grow"`
	Exp      uint32 `json:"exp"`
	Pos      int32  `json:"pos"`
}

// GmFabao 是一件法宝。
type GmFabao struct {
	FabaoID uint32 `json:"fabaoId"`
	TypeID  uint32 `json:"typeId"`
	Name    string `json:"name"`
	Grade   uint32 `json:"grade"`
	Exp     uint32 `json:"exp"`
}

// GmNeidan 是一颗内丹。
type GmNeidan struct {
	ID     uint32 `json:"id"`
	TypeID uint32 `json:"typeId"`
	Level  uint32 `json:"level"`
	Exp    uint32 `json:"exp"`
	Pos    int32  `json:"pos"`
}

// GmHome 是家园概况。
type GmHome struct {
	Grade     int32 `json:"grade"`
	Exp       int64 `json:"exp"`
	Lingqi    int64 `json:"lingqi"`
	LingqiMax int64 `json:"lingqiMax"`
	Servants  int32 `json:"servants"`
}

// GmQuest 是任务/序章进度。
type GmQuest struct {
	ActiveID       string `json:"activeId"`
	ZhanmoKills    int32  `json:"zhanmoKills"`
	ZhanmoNeed     int32  `json:"zhanmoNeed"`
	NewbieStage    int32  `json:"newbieStage"`
	NewbieStep     int32  `json:"newbieStep"`
	NewbieCount    int32  `json:"newbieCount"`
	NewbieKillMask int32  `json:"newbieKillMask"`
}

// GmMailAttach 是邮件附件。
type GmMailAttach struct {
	CType  string `json:"cType"`
	Name   string `json:"name"`
	Amount uint32 `json:"amount"`
}

// GmMail 是一封邮件（排障用，最多带 50 封）。
type GmMail struct {
	MailID  uint64         `json:"mailId"`
	Time    int64          `json:"time"`
	From    string         `json:"from"`
	Subject string         `json:"subject"`
	Claimed bool           `json:"claimed"`
	Attach  []GmMailAttach `json:"attach"`
}

// GmPlayerDetail 是角色详情响应。
type GmPlayerDetail struct {
	UID     uint32 `json:"uid"`
	Name    string `json:"name"`
	Level   uint32 `json:"level"`
	Jingjie uint32 `json:"jingjie"`
	School  int32  `json:"school"`
	Online  bool   `json:"online"`
	Scene   int32  `json:"scene"`
	PosX    int32  `json:"posX"`
	PosY    int32  `json:"posY"`

	HP      uint32 `json:"hp"`
	HPMax   uint32 `json:"hpMax"`
	MP      uint32 `json:"mp"`
	MPMax   uint32 `json:"mpMax"`
	Exp     uint32 `json:"exp"`
	ExpNext uint32 `json:"expNext"`
	Cash    uint64 `json:"cash"`
	Yuanbao uint64 `json:"yuanbao"`

	Attrs map[string]uint64 `json:"attrs"`

	BagSize  int32             `json:"bagSize"`
	Bag      []GmBagSlot       `json:"bag"`
	Pets     []GmPet           `json:"pets"`
	Skills   []uint32          `json:"skills"`
	Fabao    []GmFabao         `json:"fabao"`
	Neidan   []GmNeidan        `json:"neidan"`
	Xinfa    map[uint32]uint32 `json:"xinfa"`
	FlyTools []string          `json:"flyTools"`

	Home  GmHome  `json:"home"`
	Quest GmQuest `json:"quest"`

	MailCount int      `json:"mailCount"`
	Mail      []GmMail `json:"mail"`
}

// gmMailDetailLimit 是详情里回带的最大邮件数（邮箱可能很长）。
const gmMailDetailLimit = 50

// gmItemName 查物品名；未知 cType 回原值（详情页不因一条元数据缺失而空着）。
func gmItemName(cType string) string {
	if cType == "" {
		return ""
	}
	if m, ok := itembag.ItemMetaOf(cType); ok && m.Name != "" {
		return m.Name
	}
	return cType
}

// BuildGmPlayerDetail 把角色状态摊平成详情结构。
//
// 前提：入参必须是**快照独占副本**（GmSnapshot 的产物）。在线角色的原件由 actor
// goroutine 独占，直接传进来会在调用方读 map/slice 时与 actor 写入并发。函数是
// 导出的，复用时必须自己保证这条。
func BuildGmPlayerDetail(st *PlayerState, online bool) GmPlayerDetail {
	if st == nil {
		return GmPlayerDetail{}
	}
	d := GmPlayerDetail{
		UID:      st.UID,
		Name:     st.Name,
		Level:    st.Level,
		Jingjie:  st.JIngjie,
		School:   st.School,
		Online:   online,
		Scene:    st.SceneID,
		PosX:     st.PosX,
		PosY:     st.PosY,
		HP:       st.HP,
		HPMax:    st.HPMax,
		MP:       st.MP,
		MPMax:    st.MPMax,
		Exp:      st.Exp,
		ExpNext:  st.ExpNext,
		Cash:     st.Cash,
		Yuanbao:  st.Yuanbao,
		Attrs:    st.Attrs,
		BagSize:  st.BagSize,
		Bag:      []GmBagSlot{},
		Pets:     []GmPet{},
		Skills:   st.Skills,
		Fabao:    []GmFabao{},
		Neidan:   []GmNeidan{},
		Xinfa:    st.Xinfa.Levels,
		FlyTools: []string{},
	}

	// 背包：普通堆 + 宝石实例 + 装备实例。三者都占格（早先只展普通堆，
	// 宝石/装备在页面上完全不可见，GM 会误判物品丢失）。
	for _, b := range st.BagStacks {
		d.Bag = append(d.Bag, GmBagSlot{
			Slot: b.Slot, Kind: "stack", CType: b.CType, Name: gmItemName(b.CType),
			Amount: b.Amount, InstID: b.InstID,
		})
	}
	for instID, cType := range st.GemItems {
		d.Bag = append(d.Bag, GmBagSlot{
			Slot: st.GemSlots[instID], Kind: "gem", CType: cType, Name: gmItemName(cType),
			Amount: 1, InstID: instID,
		})
	}
	for instID, inst := range st.EquipInstances {
		if inst.Bag <= 0 {
			continue // 穿戴中，不在背包
		}
		d.Bag = append(d.Bag, GmBagSlot{
			Slot: st.BagSlotOfPos(inst.Bag, inst.Pos), Kind: "equip", CType: inst.Type,
			Name: gmItemName(inst.Type), Amount: 1, InstID: instID,
		})
	}
	// 旧装备（GE/BE/PE/OE/BT/PT）实例：同样占背包格，漏掉会让 GM 面板显示
	// 比客户端少一批物品，误判"物品丢失"（2026-12-13 100008 就少显示了 8 件）。
	for instID, inst := range st.LegacyEquipInstances {
		if inst.Bag <= 0 {
			continue // 穿戴中，不在背包
		}
		d.Bag = append(d.Bag, GmBagSlot{
			Slot: st.BagSlotOfPos(inst.Bag, inst.Pos), Kind: "legacyEquip", CType: inst.Type,
			Name: gmItemName(inst.Type), Amount: 1, InstID: instID,
		})
	}
	sort.Slice(d.Bag, func(i, j int) bool { return d.Bag[i].Slot < d.Bag[j].Slot })

	for _, s := range st.Summons {
		d.Pets = append(d.Pets, GmPet{SummonID: s.SummonID, TypeID: s.TypeID, Name: s.Name, Grade: s.Grade, Grow: s.Grow, Exp: s.Exp, Pos: s.Pos})
	}
	for _, f := range st.FabaoList {
		d.Fabao = append(d.Fabao, GmFabao{FabaoID: f.FabaoID, TypeID: f.TypeID, Name: f.Name, Grade: f.Grade, Exp: f.Exp})
	}
	for _, n := range st.NeidanPack {
		d.Neidan = append(d.Neidan, GmNeidan{ID: n.ID, TypeID: n.TypeID, Level: n.Level, Exp: n.Exp, Pos: n.Pos})
	}
	for _, ft := range st.FlyTools {
		d.FlyTools = append(d.FlyTools, ft.Type)
	}

	d.Home = GmHome{
		Grade:     st.Home.Grade,
		Exp:       st.Home.Exp,
		Lingqi:    st.Home.Lingqi,
		LingqiMax: st.Home.LingqiMax,
		Servants:  st.Home.Servants,
	}
	d.Quest = GmQuest{
		ActiveID:       st.QuestID,
		ZhanmoKills:    st.ZhanmoKills,
		ZhanmoNeed:     st.ZhanmoNeed,
		NewbieStage:    st.NewbieStage,
		NewbieStep:     st.NewbieStep,
		NewbieCount:    st.NewbieCount,
		NewbieKillMask: st.NewbieKillMask,
	}

	d.MailCount = len(st.Mailbox)
	d.Mail = []GmMail{}
	n := len(st.Mailbox)
	if n > gmMailDetailLimit {
		n = gmMailDetailLimit
	}
	for i := 0; i < n; i++ {
		m := st.Mailbox[i]
		gm := GmMail{MailID: m.MailID, Time: m.Time, From: m.From, Subject: m.Subject, Claimed: m.Claimed}
		for _, a := range m.Attach {
			gm.Attach = append(gm.Attach, GmMailAttach{CType: a.CType, Name: a.Name, Amount: a.Amount})
		}
		d.Mail = append(d.Mail, gm)
	}
	return d
}

// gmHandlePlayer GET /api/player?uid= —— 角色全字段详情。
func (m *GMService) gmHandlePlayer(w http.ResponseWriter, r *http.Request) {
	uidv := r.URL.Query().Get("uid")
	uid64, err := strconv.ParseUint(uidv, 10, 32)
	if err != nil || uid64 == 0 {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": "uid 非法"})
		return
	}
	uid := uint32(uid64)
	st, err := m.GmSnapshot(uid, gmSnapshotTimeoutDefault)
	if err != nil {
		// 区分"不存在"(404) 与"繁忙"(503)：前者 GM 应改 uid，后者该重试。
		if m.lookupSession(uid) != nil {
			gmWriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		gmWriteJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	// 以数据实际来源为准：快照可能来自 actor（在线）或磁盘（离线）。先查在线再取快照
	// 两步之间角色可能上下线，用快照后的 session 状态回填才不会出现"标记在线但数据是旧档"。
	gmWriteJSON(w, http.StatusOK, BuildGmPlayerDetail(st, m.lookupSession(uid) != nil))
}
