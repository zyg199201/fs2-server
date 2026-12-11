package fs2server

import (
	"net/http"
	"strconv"
)

// gmplayer.go —— 角色全字段详情（GET /api/player?uid=）。
//
// 只读聚合：把 PlayerState 的各个分区摊平成一份 JSON 给 GM 页面。
// 在线角色必须走 GmSnapshot（actor 内深拷贝），否则 HTTP goroutine 直接读
// Attrs/BagStacks/Mailbox 会与 actor 写入并发、触发 fatal error。

// GmBagSlot 是背包里的一堆/一件。
type GmBagSlot struct {
	Slot   int32  `json:"slot"`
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
	TypeID uint32 `json:"typeId"`
	Level  uint32 `json:"level"`
	Exp    uint32 `json:"exp"`
	Pos    int32  `json:"pos"`
}

// GmHome 是家园概况。
type GmHome struct {
	Grade    int32 `json:"grade"`
	Exp      int64 `json:"exp"`
	Lingqi   int64 `json:"lingqi"`
	LingqiMax int64 `json:"lingqiMax"`
	Servants int32 `json:"servants"`
}

// GmQuest 是任务/序章进度。
type GmQuest struct {
	ActiveID    string `json:"activeId"`
	ZhanmoKills int32  `json:"zhanmoKills"`
	ZhanmoNeed  int32  `json:"zhanmoNeed"`
	NewbieStage int32  `json:"newbieStage"`
	NewbieStep  int32  `json:"newbieStep"`
	NewbieCount int32  `json:"newbieCount"`
	NewbieKillMask int32 `json:"newbieKillMask"`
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

	BagSize int32       `json:"bagSize"`
	Bag     []GmBagSlot `json:"bag"`
	Pets    []GmPet     `json:"pets"`
	Skills  []uint32    `json:"skills"`
	Fabao   []GmFabao   `json:"fabao"`
	Neidan  []GmNeidan  `json:"neidan"`
	Xinfa   map[uint32]uint32 `json:"xinfa"`
	FlyTools []string   `json:"flyTools"`

	Home  GmHome  `json:"home"`
	Quest GmQuest `json:"quest"`

	MailCount int      `json:"mailCount"`
	Mail      []GmMail `json:"mail"`
}

// gmMailDetailLimit 是详情里回带的最大邮件数（邮箱可能很长）。
const gmMailDetailLimit = 50

// BuildGmPlayerDetail 把角色状态摊平成详情结构。只读，不改入参。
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

	// 背包：普通堆 + 宝石 + 散在背包里的装备实例（只展普通堆，装备实例走法宝/装备面板）。
	for _, b := range st.BagStacks {
		name := b.CType
		if m, ok := ItemMetaOf(b.CType); ok {
			name = m.Name
		}
		d.Bag = append(d.Bag, GmBagSlot{Slot: b.Slot, CType: b.CType, Name: name, Amount: b.Amount, InstID: b.InstID})
	}

	for _, s := range st.Summons {
		d.Pets = append(d.Pets, GmPet{SummonID: s.SummonID, TypeID: s.TypeID, Name: s.Name, Grade: s.Grade, Grow: s.Grow, Exp: s.Exp, Pos: s.Pos})
	}
	for _, f := range st.FabaoList {
		d.Fabao = append(d.Fabao, GmFabao{FabaoID: f.FabaoID, TypeID: f.TypeID, Name: f.Name, Grade: f.Grade, Exp: f.Exp})
	}
	for _, n := range st.NeidanPack {
		d.Neidan = append(d.Neidan, GmNeidan{TypeID: n.TypeID, Level: n.Level, Exp: n.Exp, Pos: n.Pos})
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
func (s *Server) gmHandlePlayer(w http.ResponseWriter, r *http.Request) {
	uidv := r.URL.Query().Get("uid")
	uid64, err := strconv.ParseUint(uidv, 10, 32)
	if err != nil || uid64 == 0 {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": "uid 非法"})
		return
	}
	uid := uint32(uid64)
	online := s.lookupSession(uid) != nil

	st, err := s.GmSnapshot(uid, gmSnapshotTimeoutDefault)
	if err != nil {
		// 区分"不存在"(404) 与"繁忙"(503)：前者 GM 应改 uid，后者该重试。
		if online {
			gmWriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		gmWriteJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	gmWriteJSON(w, http.StatusOK, BuildGmPlayerDetail(st, online))
}
