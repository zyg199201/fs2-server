package fs2server

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
)

// npcs.go —— 场景 NPC 数据与菜单（Python stub_login.py:1874-1920 移植）。
// 数据源：embed/data/npcs.json（276 NPC / 40 场景，从 info_world_npc.lua.dec 导出）。

// NPC 是一条场景 NPC 配置。
type NPC struct {
	Scene   int32  `json:"scene"`
	WhichFS int32  `json:"whichfs"`
	SubType string `json:"sub_type"`
	X       int32  `json:"x"`
	Y       int32  `json:"y"`
	Icon    int32  `json:"icon"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Title   string `json:"title"`
}

// NPCData 是 npcs.json 的顶层结构。
type NPCData struct {
	Scenes map[string][]NPC `json:"scenes"`
	byID   map[int32]NPC    // 实体 id -> NPC（加载时构建，避免从 id 反推场景）
}

// NPCByID 按实体 id 查 NPC。
func (d *NPCData) NPCByID(id int32) (NPC, bool) {
	if d == nil {
		return NPC{}, false
	}
	n, ok := d.byID[id]
	return n, ok
}

// MenuOption 是菜单里的一项（type, text, state）。
type MenuOption struct {
	Type  string
	Text  string
	State int32
}

// MenuAction 是菜单项对应的动作（供 331 menu_return 分派）。
type MenuAction struct {
	Kind string // teleport / talk / quest_accept / quest_finish / nothing
	Args []interface{}
}

// NPCMenu 是点击 NPC 后生成的菜单快照。
type NPCMenu struct {
	NPCID   int32
	Name    string
	Title   string
	Options []MenuOption
	Actions []MenuAction
}

// TeleportDest 是车夫能送到的城镇（Python TELEPORT_DESTS）。
var TeleportDest = []struct {
	Name        string
	Scene, X, Y int32
}{
	{"安阳", 1001, 100, 100},
	{"西岐", 1002, 100, 100},
	{"李靖府", 1003, 100, 100},
}

// npcNameColor 默认金色（ARGB 0xFFFEDC8D? 用 Python 实测值）。
const npcNameColorDefault uint32 = 4294958439

var (
	npcOnce sync.Once
	npcData *NPCData
	npcErr  error
)

// LoadNPCData 加载 embed 的 npcs.json（单例）。
func LoadNPCData() (*NPCData, error) {
	npcOnce.Do(func() {
		npcData, npcErr = loadNPCDataFromFS(embedAll)
	})
	return npcData, npcErr
}

func loadNPCDataFromFS(fsys fs.FS) (*NPCData, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/npcs.json")
	if err != nil {
		return nil, fmt.Errorf("读 npcs.json: %w", err)
	}
	var d NPCData
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("解析 npcs.json: %w", err)
	}
	d.byID = map[int32]NPC{}
	for sceneKey, list := range d.Scenes {
		var sceneID int32
		fmt.Sscanf(sceneKey, "%d", &sceneID)
		for i, n := range list {
			d.byID[NPCEntityID(sceneID, i)] = n
		}
	}
	return &d, nil
}

// NPCsInScene 返回某场景的 NPC 列表（按索引稳定）。
func NPCsInScene(sceneID int32) []NPC {
	d, err := LoadNPCData()
	if err != nil {
		return nil
	}
	return d.Scenes[fmt.Sprintf("%d", sceneID)]
}

// NPCEntityID 按 场景+序号 派生实体 id，避开玩家 uid（Python npc_entity_id）。
func NPCEntityID(sceneID int32, index int) int32 {
	return 200000 + (sceneID%1000)*1000 + int32(index)
}

// BuildAddNPC 构造 pid=16 add_npc（严格 9 字段，pos 是打包坐标）。
func BuildAddNPC(id, icon int32, name string, x, y int32, title string) []byte {
	p := u32LE(16)
	p = append(p, i32LE(id)...)
	p = append(p, i32LE(icon)...)
	p = append(p, i32LE(packPos(x, y))...)
	p = append(p, strLE(name)...)
	p = append(p, strLE(title)...)
	p = append(p, i32LE(0)...) // addon
	p = append(p, i32LE(0)...) // dir
	p = append(p, i32LE(0)...) // is_effect_npc
	p = append(p, i32LE(0)...) // flytoolid
	return p
}

// BuildNameTitleColor 构造 pid=21（ARGB 颜色）。
func BuildNameTitleColor(id int32, nameColor uint32) []byte {
	p := u32LE(21)
	p = append(p, u32LE(uint32(id))...)
	p = append(p, u32LE(nameColor)...)
	return append(p, u32LE(0)...)
}

// BuildMenu 构造 pid=326 菜单。
func BuildMenu(id int32, charName, title string, options []MenuOption, resid int32) []byte {
	p := u32LE(326)
	p = append(p, i32LE(id)...)
	p = append(p, i32LE(resid)...)
	p = append(p, strLE(charName)...)
	p = append(p, strLE("")...) // char_title
	p = append(p, strLE(title)...)
	p = append(p, u32LE(uint32(len(options)))...)
	for _, o := range options {
		p = append(p, strLE(o.Type)...)
		p = append(p, strLE(o.Text)...)
		p = append(p, i32LE(o.State)...)
	}
	return append(p, i32LE(0)...) // mtype
}

// NPCMenuFor 按 NPC 名字/类型生成菜单（Python npc_menu_for 子集）。
func NPCMenuFor(id int32, n NPC) NPCMenu {
	name := n.Name
	if name == "" {
		name = fmt.Sprintf("npc%d", id)
	}
	m := NPCMenu{NPCID: id, Name: name}
	textOpt := func(text string) MenuOption { return MenuOption{Type: "text", Text: text, State: 0} }

	switch {
	case strings.Contains(name, "车夫") || strings.Contains(n.Title, "传送"):
		m.Title = "客官要去哪里？我送您一程。"
		for _, d := range TeleportDest {
			m.Options = append(m.Options, textOpt("去"+d.Name))
			m.Actions = append(m.Actions, MenuAction{Kind: "teleport", Args: []interface{}{d.Scene, d.X, d.Y}})
		}
		m.Options = append(m.Options, textOpt("算了"))
		m.Actions = append(m.Actions, MenuAction{Kind: "nothing"})
	case strings.Contains(name, "铁匠") || strings.Contains(n.Title, "铁匠"):
		m.Title = "要打造装备吗？炉子正热着。"
		m.Options = []MenuOption{
			textOpt("领取历练任务"), textOpt("提交历练任务"),
			textOpt("领取斩妖任务"), textOpt("提交斩妖任务"),
			textOpt("切磋一场"), textOpt("算了"),
		}
		m.Actions = []MenuAction{
			{Kind: "quest_accept"}, {Kind: "quest_finish"},
			{Kind: "quest_accept", Args: []interface{}{"zhixian_zyM001"}},
			{Kind: "quest_finish", Args: []interface{}{"zhixian_zyM001"}},
			{Kind: "fight"}, {Kind: "nothing"},
		}
	default:
		m.Title = "有什么能帮你的？"
		m.Options = []MenuOption{textOpt("说说话"), textOpt("算了")}
		m.Actions = []MenuAction{
			{Kind: "talk", Args: []interface{}{"你好，这是本地 Go 服务端的 NPC。"}},
			{Kind: "nothing"},
		}
	}
	return m
}

// menuTable 保存已推送 NPC 的菜单快照，供 331 点击回调查表。
var (
	menuMu    sync.RWMutex
	menuTable = map[int32]NPCMenu{}
)

// MenuForNPC 取已登记的 NPC 菜单。
func MenuForNPC(id int32) (NPCMenu, bool) {
	menuMu.RLock()
	defer menuMu.RUnlock()
	m, ok := menuTable[id]
	return m, ok
}

// pushSceneNPCs 的实现：先推 player_detail + add_npc + player_info + 金名，
// 每个 NPC 登记菜单。由 login.go 的占位方法调用。
func (s *Server) pushSceneNPCsImpl(sess *session, sceneID int32) {
	list := NPCsInScene(sceneID)
	for i, n := range list {
		id := NPCEntityID(sceneID, i)
		s.sendPacket(sess, BuildPlayerDetail(id, n.Icon, 1, n.Name, n.Title, "", 1, 1))
		s.sendPacket(sess, BuildAddNPC(id, n.Icon, n.Name, n.X, n.Y, n.Title))
		s.sendPacket(sess, BuildPlayerInfoFull(id, 0, n.Title, n.Name, 0))
		s.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
		menu := NPCMenuFor(id, n)
		menuMu.Lock()
		menuTable[id] = menu
		menuMu.Unlock()
	}
}

// BuildNPCTalk 构造 pid=327 npc_talk。
func BuildNPCTalk(icon int32, name, title, msg string) []byte {
	p := u32LE(327)
	p = append(p, i32LE(1)...) // talkid
	p = append(p, u32LE(1)...) // pages
	p = append(p, i32LE(icon)...)
	p = append(p, strLE(name)...)
	p = append(p, strLE(title)...)
	return append(p, strLE(msg)...)
}

// HandleClickNPC 处理 pid=36：点击 NPC -> 326 菜单。
func (s *Server) HandleClickNPC(sess *session, npcID int32) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	m, ok := MenuForNPC(npcID)
	if !ok {
		// 菜单表未登记（例如测试关掉了 NPC 推送）：按实体 id 查数据现场构造。
		d, derr := LoadNPCData()
		n, found := NPC{}, false
		if derr == nil {
			n, found = d.NPCByID(npcID)
		}
		if !found {
			s.sendPacket(sess, BuildNPCTalk(10001, "", "", "你好，这是本地 Go 服务端的 NPC。"))
			return
		}
		m = NPCMenuFor(npcID, n)
		menuMu.Lock()
		menuTable[npcID] = m
		menuMu.Unlock()
	}
	// 记录当前连接的菜单上下文（含 npc id），供 331 回查。
	if sess.menuNPC == 0 {
		sess.menuNPC = npcID
	}
	s.sendPacket(sess, BuildMenu(npcID, m.Name, m.Title, m.Options, 10001))
}

// HandleMenuReturn 处理 pid=331：菜单返回。index 从 1 开始（Python 踩坑）。
func (s *Server) HandleMenuReturn(sess *session, npcID, index int32) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	m, ok := MenuForNPC(npcID)
	if !ok {
		d, derr := LoadNPCData()
		n, found := NPC{}, false
		if derr == nil {
			n, found = d.NPCByID(npcID)
		}
		if !found {
			return
		}
		m = NPCMenuFor(npcID, n)
	}
	if index < 1 || int(index) > len(m.Actions) {
		return
	}
	act := m.Actions[index-1]
	st := sess.actor.State
	switch act.Kind {
	case "teleport":
		if len(act.Args) < 3 {
			return
		}
		sid, _ := act.Args[0].(int32)
		gx, _ := act.Args[1].(int32)
		gy, _ := act.Args[2].(int32)
		s.sendPacket(sess, BuildEnterScene(sid, gx*16, gy*16))
		st.SceneID, st.PosX, st.PosY = sid, gx, gy
		s.saveCoord(st, "npc_teleport")
		// 换图后 scene:clear() 清掉所有实体，必须重推 NPC/玩家
		s.pushSceneNPCs(sess, sid)
	case "talk":
		text := ""
		if len(act.Args) > 0 {
			text, _ = act.Args[0].(string)
		}
		s.sendPacket(sess, BuildNPCTalk(10001, m.Name, "", text))
	case "quest_accept", "quest_finish":
		// 面板交给 Task 7 的 488/489 真接/交；这里只发 473/474 面板。
		taskID := "stub_test_mission_1"
		if len(act.Args) > 0 {
			taskID, _ = act.Args[0].(string)
		}
		if act.Kind == "quest_accept" {
			s.sendPacket(sess, BuildShowQuestPanel(473, taskID, m.Name, 10001, npcID))
		} else {
			s.sendPacket(sess, BuildShowQuestPanel(474, taskID, m.Name, 10001, npcID))
		}
	case "zhanmo_fight":
		// 斩妖怪战斗入口：只有接过斩妖任务才开打
		if st.QuestID == "zhixian_zyM001" {
			s.StartFight(sess, true)
		} else {
			s.sendPacket(sess, BuildNPCTalk(10001, "", "", "这里已经没有可斩的妖了。"))
		}
	case "fight":
		s.StartFight(sess, false)
	case "nothing":
		// 不做任何事
	}
	_ = st
}

// BuildShowQuestPanel 构造 473/474 任务面板（id, text, name, icon, npcid + 简化字段）。
func BuildShowQuestPanel(pid uint32, taskID, name string, icon, npcID int32) []byte {
	p := u32LE(pid)
	p = append(p, strLE(taskID)...)
	p = append(p, strLE("任务："+taskID)...)
	p = append(p, strLE(name)...)
	p = append(p, i32LE(icon)...)
	return append(p, i32LE(npcID)...)
}

// SortedScenes 返回场景 id 的有序列表（便于测试/诊断）。
func (d *NPCData) SortedScenes() []int {
	out := []int{}
	for k := range d.Scenes {
		var v int
		if _, err := fmt.Sscanf(k, "%d", &v); err == nil {
			out = append(out, v)
		}
	}
	sort.Ints(out)
	return out
}
