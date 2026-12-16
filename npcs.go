package fs2server

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"math"
	"sort"
	"strings"
	"sync"
)

// DirTo8 把「从 (fx,fy) 指向 (tx,ty)」的方向量化成原版客户端 add_npc(16)
// dir 字段的 8 向编码（0..7）。
//
// 权威来源是原版客户端 fsrunner.exe 里 fchar 取朝向资源的分支（反汇编
// 0x64bf30 起，动作属于 stand/stand2/run/walk/fly/float/flyshadow/floatshadow）：
// dir%8 先查 0xc8480c 的表 [0,1,2,5,4,5,2,1] 得到要加载的 .N.fsi 后缀，
// 再按 fileIdx != dir 置水平镜像（即 dir 3/6/7 镜像）。资源 .N 的实际画法：
// .0=正背(上) .1=背偏左(左上) .2=左侧 .4=正面(下) .5=正面偏右(右下)，
// 镜像补出 .5→左下、.2→右、.1→右上。于是客户端 dir 的真实语义是（屏幕
// 俯视逆时针，0=正上）：
//
//	0=上(正背) 1=左上 2=左 3=左下 4=下(正面) 5=右下 6=右 7=右上
//
// 之前照搬 waiter.lua 的 DIR_*（0=右下…）并直接当 add_npc dir 发，方向全歪
// （2026-12-16 玩家反馈「NPC 朝向全都是错的」「还是歪的」）。
// 37 寻路包的方向字节又是另一套 1..8（1=右上…8=右），三者都不能混用。
// 同点（无差值）返回 0 = 正背朝向。
func DirTo8(fx, fy, tx, ty int32) int32 {
	dx, dy := tx-fx, ty-fy
	if dx == 0 && dy == 0 {
		return 0
	}
	ang := math.Atan2(float64(dy), float64(dx)) // 屏幕坐标 y 向下：-π..π
	idx := int(math.Round(ang / (math.Pi / 4)))
	if idx < 0 {
		idx += 8
	}
	if idx >= 8 {
		idx -= 8
	}
	// idx: 0=右 1=右下 2=下 3=左下 4=左 5=左上 6=上 7=右上
	table := [8]int32{6, 5, 4, 3, 2, 1, 0, 7}
	return table[idx]
}

// NpcDefaultDir 是所有场景 NPC 的默认朝向：与 PY 基准服务端
// （fs2_emu_dev/tools/stub_login.py）保持一致 —— push_scene_npcs 和斩妖怪
// 刷实体调用 build_add_npc 时都不传 ndir，ndir 默认 0；PY 服务端全程没有
// 任何按玩家方位算方向的逻辑。
//
// 资料核对：原版 info_world_npc 没有朝向字段；134 个 NPC icon 里 124 个
// 只有 stand.1(背)/stand.5(正面) 两套贴图，6 个单朝向只有 .5，只有 2 个
// 五套齐全。实测客户端收到 dir=0 就显示 stand.5.fsi 正面（周公旦 31008
// 23:36 日志 dir=0 → 截图为 31008.5），只有 dir=0 能保证单朝向模型也有实体。
// 此前按玩家方位算 dir（以及后来统一发 5）都偏离了 PY 基准。
const NpcDefaultDir int32 = 0

// singleDirIcons 是资源里只有「单朝向」的静态模型：其 stand 只有 .5 一套贴图，
// 客户端按 add_npc(16) 的 dir 取逻辑帧时只认 dir=0（回退到唯一一份 .5），
// 其它值越界取不到帧、模型整个不画只剩名字，表现成「NPC 没有实体、点不到」
// （2026-12-16 玩家反馈西岐告示牌 321 / icon=31125）。
//
//	31125 = 西岐告示牌
//	44010 = 家族守护金桔
//	31086 = 姻缘石
//	53013 = 泾河龙珠
//	32050 = 轩辕
//	51001 = 缎带
var singleDirIcons = map[int32]bool{
	31125: true, 44010: true, 31086: true, 53013: true, 32050: true, 51001: true,
}

// IsSingleDirIcon 报告该 icon 是否为单朝向静态模型（add_npc 的 dir 必须写 0）。
func IsSingleDirIcon(icon int32) bool { return singleDirIcons[icon] }

// NpcDirFor 返回「这个 NPC 应该朝哪个方向」：统一 PY 基准默认值（NpcDefaultDir=0）。
//
// 动态刷出的 NPC（任务怪、押镖随从、副本执事、世界 boss、斩妖怪）都走这里；
// PY 基准里斩妖怪刷实体同样不传 ndir，所以静态/动态 NPC 一律发 0 即可
// 显示正面（stand.5.fsi）。16 包的 dir 是客户端 fchar 方向域，不能写 37
// 寻路包的 1..8，也不要按玩家方位去算（原版 stand 资源没有 8 向贴图）。
func NpcDirFor(sess *session, x, y int32) int32 {
	return NpcDefaultDir
}

// npcs.go —— 场景 NPC 数据与菜单（Python stub_login.py:1874-1920 移植）。
// 数据源：embed/data/npcs.json（276 NPC / 40 场景，从 info_world_npc.lua.dec 导出）。

// NPC 是一条场景 NPC 配置。
type NPC struct {
	// NpcID 是**客户端本地的 npc id**（info_world_npc.lua.dec 的 [N] = {...} 下标）。
	//
	// 为什么必须用原版 id（真机 2026-12-07 "药店老板生成在屏幕外"）：
	// 客户端 net 层的 add_npc(16) 会用收到的 id 去查自己的 world_npc_list，
	// 拿不到 Path/Icon 等本地资源就退化成按本地表坐标渲染。早先服务端自造
	// id（200000 + 场景*1000 + 序号，如 219000），客户端永远查不到，
	// 于是无论服务端推什么坐标，屏幕上贴的还是本地表的旧位置 (39,20)。
	// 用原版 id 后客户端的本地资源与实体才真正对上。
	NpcID   int32  `json:"npc_id"`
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

// NPCByNameAndScene 按 NPC 名字 + 场景查 NPC（启动期校验 quest_config 引用的 NPC 是否真实存在）。
func (d *NPCData) NPCByNameAndScene(name string, scene int32) (NPC, bool) {
	if d == nil || name == "" {
		return NPC{}, false
	}
	list, ok := d.Scenes[int32Str(scene)]
	if !ok {
		return NPC{}, false
	}
	for _, n := range list {
		if n.Name == name && n.Scene == scene {
			return n, true
		}
	}
	return NPC{}, false
}

// NPCIconByNameAndScene 按名字+场景查 NPC icon，找不到返回 0。
func NPCIconByNameAndScene(name string, scene int32) int32 {
	d, err := LoadNPCData()
	if err != nil {
		return 0
	}
	if n, ok := d.NPCByNameAndScene(name, scene); ok {
		return n.Icon
	}
	return 0
}

// int32Str 把 int32 → string（npcs.json 的 Scenes map key 是场景号字符串）。
func int32Str(n int32) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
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
	Icon    int32 // 对话框立绘资源（客户端 npcmenu 用它加载 256/<icon>.fsi）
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
// 0xFFFFD9E7：NPC **名字**的默认色（淡粉白）。注意 21 号协议只改名字颜色，
// 称号颜色要在客户端用 set_title_color 单独设置（2026-12-11 用户纠正：
// 改这个常量只会让名字变粉，称号不变）。
const npcNameColorDefault uint32 = 4294958439

// npcTitleColorPink = 0xFFFF69B4（Hot Pink）：所有 NPC 头顶称号统一粉红色。
const npcTitleColorPink uint32 = 0xFFFF69B4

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
			// 注意：这里**不能**调 NPCEntityID —— 它会反过来调 NPCsInScene
			// -> LoadNPCData，而本函数正在 sync.Once.Do 内部，会直接死锁。
			// 就地按同一口径算 id（优先原版 npc_id，缺省退回场景+序号）。
			id := n.NpcID
			if id <= 0 {
				id = 200000 + (sceneID%1000)*1000 + int32(i)
			}
			d.byID[id] = n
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

// NPCEntityID 返回 NPC 的实体 id：**优先用客户端原版 id**（NPC.NpcID），
// 只有在数据缺 id 时才退回「场景+序号」派生（Python npc_entity_id）。
//
// 为什么必须优先原版 id（真机 2026-12-07 "药店老板生成在屏幕外"）：
// 客户端 add_npc(16) 用收到的 id 去查自己的 world_npc_list（id 21..345）。
// 自造 id（如 219000）查不到，客户端就按本地表坐标渲染，服务端推的 (45,20)
// 完全不起作用 —— 屏幕上贴的还是本地的 (39,20)。
func NPCEntityID(sceneID int32, index int) int32 {
	list := NPCsInScene(sceneID)
	if index >= 0 && index < len(list) && list[index].NpcID > 0 {
		return list[index].NpcID
	}
	return 200000 + (sceneID%1000)*1000 + int32(index)
}

// BuildAddNPC 构造 pid=16 add_npc（严格 9 字段，pos 是打包坐标）。
//
// dir 是可选的第 7 个参数，取值为原版客户端 fchar 朝向编码 0..7
// （见 DirTo8）；不传就写 0 = 正背朝向。
func BuildAddNPC(id, icon int32, name string, x, y int32, title string, dirOpt ...int32) []byte {
	dir := int32(0)
	if len(dirOpt) > 0 {
		dir = dirOpt[0]
	}
	p := u32LE(16)
	p = append(p, i32LE(id)...)
	p = append(p, i32LE(icon)...)
	p = append(p, i32LE(packPos(x, y))...)
	p = append(p, strLE(name)...)
	p = append(p, strLE(title)...)
	p = append(p, i32LE(0)...) // addon
	p = append(p, i32LE(dir)...)
	p = append(p, i32LE(0)...) // is_effect_npc
	p = append(p, i32LE(0)...) // flytoolid
	return p
}

// BuildNameTitleColor 构造 pid=21 msg_name_title_color_s：
//
//	[char_id][name_color][title_color]
//
// 注意第三个字段是**称号颜色**，此前一直写 0（黑色），所以 NPC 头顶称号
// 始终是黑的（2026-12-11 用户反馈“要称号粉红，不是名字”）。
// 现在统一给粉红 npcTitleColorPink，名字仍用调用方传入的 nameColor。
func BuildNameTitleColor(id int32, nameColor uint32) []byte {
	p := u32LE(21)
	p = append(p, u32LE(uint32(id))...)
	p = append(p, u32LE(nameColor)...)
	return append(p, u32LE(npcTitleColorPink)...)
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

// mergeQuestMenu 把主线任务项合并进原菜单，保留 NPC 原有功能（商店/传送等）。
// qm 的末两项固定是“说说话/离开”兜底；任务项 = len-2。
func mergeQuestMenu(base, qm NPCMenu) NPCMenu {
	if len(qm.Options) <= 2 {
		return base // 没有任务项，保持原菜单
	}
	n := len(qm.Options) - 2
	out := base
	out.Options = append(append([]MenuOption{}, qm.Options[:n]...), base.Options...)
	out.Actions = append(append([]MenuAction{}, qm.Actions[:n]...), base.Actions...)
	return out
}

// NPCMenuFor 按 NPC 名字/类型生成菜单（Python npc_menu_for 子集）。
func NPCMenuFor(id int32, n NPC) NPCMenu {
	name := n.Name
	if name == "" {
		name = fmt.Sprintf("npc%d", id)
	}
	m := NPCMenu{NPCID: id, Name: name, Icon: n.Icon}
	textOpt := func(text string) MenuOption { return MenuOption{Type: "text", Text: text, State: 0} }

	switch {
	case n.SubType == "单人挑战":
		// 无极玄关专用 NPC（sub_type=单人挑战）。
		// 注意：不能并入 "挑战"——主城「泾河龙珠」的 sub_type 就是"挑战"，
		// 那是境界挑战任务领取人，误并会把它变成玄关入口。
		m.Title = "要挑战无极玄关吗？"
		m.Options = []MenuOption{
			textOpt("挑战无极玄关"), textOpt("说说话"), textOpt("算了"),
		}
		dialog := GetNPCDialog(name)
		if dialog == "" {
			dialog = "想挑战极限吗？这里可以检验你的实力。"
		}
		m.Actions = []MenuAction{
			{Kind: "start_xuanguan"},
			{Kind: "talk", Args: []interface{}{dialog}},
			{Kind: "nothing"},
		}
	case n.SubType == "副本":
		// 副本场景内的 BOSS NPC（npcs.json 的 sub_type=副本，坐标来自
		// info_world_npc.lua.dec）。进本后不再自动开战：点它才挑战当前关。
		m.Title = "要挑战「" + name + "」吗？"
		m.Options = []MenuOption{
			textOpt("挑战 " + name), textOpt("说说话"), textOpt("算了"),
		}
		// 使用客户端对话脚本中的内容
		dialog := GetNPCDialog(name)
		if dialog == "" {
			dialog = "此关尚待挑战。"
		}
		m.Actions = []MenuAction{
			{Kind: "shajie_boss_fight", Args: []interface{}{name}},
			{Kind: "talk", Args: []interface{}{dialog}},
			{Kind: "nothing"},
		}
	case n.SubType == "shajie_exit":
		// emulator convenience：无队伍/场景不一致重登时服务端临时生成的
		// “离开副本”入口，不是权威世界 NPC（坐标取玩家当前位置，见 PushShajieTempExitNPCAt）。
		m.Title = "要离开当前杀劫副本吗？"
		m.Options = []MenuOption{textOpt("离开副本"), textOpt("算了")}
		m.Actions = []MenuAction{
			{Kind: "shajie_leave"},
			{Kind: "nothing"},
		}
	case n.SubType == "副本传送":
		// 副本传送 NPC（杨戬「午门法场传送人」等）：必须放在通用「传送」分支之前，
		// 否则 Title 含"传送"会先命中车夫分支，只生成去城镇的选项（真机根因）。
		// 副本名只读 shajie_data.json，不在 Go 里硬编码中文副本名。
		data, derr := LoadShajieData()
		copyName, copyID := "", int32(0)
		if derr == nil {
			copyName, copyID = ShajieCopyForNPC(n, data)
		}
		m.Title = "要查询或进入杀劫副本吗？"
		if copyName != "" {
			m.Title = "要查询或进入「" + copyName + "」杀劫副本吗？"
		}
		m.Options = []MenuOption{
			textOpt("查询杀劫"), textOpt("进入副本"), textOpt("算了"),
		}
		m.Actions = []MenuAction{
			{Kind: "shajie_query"},
			{Kind: "shajie_enter", Args: []interface{}{copyName, copyID}},
			{Kind: "nothing"},
		}
	case strings.Contains(name, "车夫") || strings.Contains(n.Title, "传送"):
		m.Title = "客官要去哪里？我送您一程。"
		for _, d := range TeleportDest {
			m.Options = append(m.Options, textOpt("去"+d.Name))
			m.Actions = append(m.Actions, MenuAction{Kind: "teleport", Args: []interface{}{d.Scene, d.X, d.Y}})
		}
		m.Options = append(m.Options, textOpt("说说话"))
		m.Actions = append(m.Actions, MenuAction{Kind: "talk", Args: []interface{}{getDialogOrDefault(name, "客官要去哪里？我送您一程。")}})
		m.Options = append(m.Options, textOpt("算了"))
		m.Actions = append(m.Actions, MenuAction{Kind: "nothing"})
	case strings.Contains(name, "药店"):
		// 药店老板：购买药品（商品与价格来自 embed/data/npc_shops.json）。
		title := "需要什么药品？"
		if shop := NPCShopForName(name); shop != nil && shop.Title != "" {
			title = shop.Title
		}
		m.Title = title
		m.Options = []MenuOption{
			textOpt("购买药品"), textOpt("说说话"), textOpt("算了"),
		}
		m.Actions = []MenuAction{
			{Kind: "shop"},
			{Kind: "talk", Args: []interface{}{getDialogOrDefault(name, "有病治病，无病强身。")}},
			{Kind: "nothing"},
		}
	case strings.Contains(name, "铁匠") || strings.Contains(n.Title, "铁匠"):
		m.Title = "要打造装备吗？炉子正热着。"
		m.Options = []MenuOption{
			textOpt("领取历练任务"), textOpt("提交历练任务"),
			textOpt("领取斩妖任务"), textOpt("提交斩妖任务"),
			textOpt("切磋一场"), textOpt("说说话"), textOpt("算了"),
		}
		m.Actions = []MenuAction{
			{Kind: "quest_accept"}, {Kind: "quest_finish"},
			{Kind: "quest_accept", Args: []interface{}{"zhixian_zyM001"}},
			{Kind: "quest_finish", Args: []interface{}{"zhixian_zyM001"}},
			{Kind: "fight"},
			{Kind: "talk", Args: []interface{}{getDialogOrDefault(name, "要打造装备吗？炉子正热着。")}},
			{Kind: "nothing"},
		}
	case n.NpcID == 263 || name == "灵隐":
		// 灵隐：护送任务领取人（活动面板 act_npcid=263）。
		// 菜单动作由 331 分派到 escort_panel / escort_xgsh（见 HandleMenuReturn）。
		m.Title = "要领取护送任务吗？"
		m.Options = []MenuOption{
			textOpt("领取护送任务"), textOpt("星灵护送"),
			textOpt("说说话"), textOpt("算了"),
		}
		m.Actions = []MenuAction{
			{Kind: "escort_panel"},
			{Kind: "escort_xgsh"},
			{Kind: "talk", Args: []interface{}{getDialogOrDefault(name, "护送任务是高额经验奖励的常规任务，品质越高经验越多。")}},
			{Kind: "nothing"},
		}
	case n.NpcID == answerNPCID || name == answerNPCName:
		// 纪灵：每日答题（活动 42）领取人。问答走菜单四选一降级版，
		// 入口 action=answer_start，由 HandleMenuReturn 分派。
		m.Title = "今日答题涨涨知识，还能拿赏金。"
		m.Options = []MenuOption{
			textOpt("每日答题"), textOpt("说说话"), textOpt("算了"),
		}
		m.Actions = []MenuAction{
			{Kind: "answer_start"},
			{Kind: "talk", Args: []interface{}{getDialogOrDefault(name, "每天回答 5 个账号安全小问题，可得经验与赏金。")}},
			{Kind: "nothing"},
		}
	default:
		m.Title = "有什么能帮你的？"
		m.Options = []MenuOption{textOpt("说说话"), textOpt("算了")}
		// 使用客户端对话脚本中的内容，而不是固定文本
		dialog := GetNPCDialog(name)
		if dialog == "" {
			dialog = "你好，这是本地 Go 服务端的 NPC。"
		}
		m.Actions = []MenuAction{
			{Kind: "talk", Args: []interface{}{dialog}},
			{Kind: "nothing"},
		}
	}
	return m
}

// NPCMenuForPlayer 按玩家的实时任务状态生成菜单。
//
// 只有万兽鼎相关的两类 NPC 走这里：灵兽仙子（领取/继续/提交）与四魔念
// （当前阶段可挑战）。其它 NPC 回落 NPCMenuFor 的静态菜单，避免波及
// 铁匠/车夫等已验证菜单。
func NPCMenuForPlayer(st *PlayerState, id int32, n NPC) NPCMenu {
	if n.NpcID == WanshouQuestNPCID() || n.Name == "灵兽仙子" {
		return wanshouNPCMenu(st, id, n)
	}
	if stage, ok := WanshouStageForMonster(n.Name); ok {
		return wanshouMonsterMenu(st, id, n, stage)
	}
	return NPCMenuFor(id, n)
}

// IsDynamicMenuNPCByID 按实体 id 判断是否动态菜单 NPC（查不到数据返回 false）。
func IsDynamicMenuNPCByID(npcID int32) bool {
	d, err := LoadNPCData()
	if err != nil {
		return false
	}
	n, ok := d.NPCByID(npcID)
	return ok && IsDynamicMenuNPC(n)
}

// IsDynamicMenuNPC 判断该 NPC 是否需要按玩家状态实时重建菜单。
func IsDynamicMenuNPC(n NPC) bool {
	if n.NpcID == WanshouQuestNPCID() || n.Name == "灵兽仙子" {
		return true
	}
	_, ok := WanshouStageForMonster(n.Name)
	return ok
}

// wanshouNPCMenu 生成灵兽仙子菜单：等级不足只说说话；未接可领；进行中
// 可继续；击杀达标可提交。option.state 1/2/3 对应客户端底部的
// 接受任务/继续任务/完成任务按钮。
func wanshouNPCMenu(st *PlayerState, id int32, n NPC) NPCMenu {
	m := NPCMenu{NPCID: id, Name: n.Name, Title: n.Title, Icon: n.Icon}
	textOpt := func(text string) MenuOption {
		return MenuOption{Type: "text", Text: text, State: 0}
	}
	dialog := getDialogOrDefault(n.Name, "将灵兽放入万兽鼎中进行修炼，可使灵兽获得经验或提升灵兽的亲密度。")
	talk := MenuAction{Kind: "talk", Args: []interface{}{dialog}}
	none := MenuAction{Kind: "nothing"}

	levelMin := WanshouQuestLevelMin()
	if st == nil || st.Level < levelMin {
		m.Title = "达到 41 级后可领取万兽鼎任务"
		m.Options = []MenuOption{textOpt("说说话"), textOpt("算了")}
		m.Actions = []MenuAction{talk, none}
		return m
	}

	if !WanshouActive(st) {
		first, ok := WanshouFirstStage()
		if !ok {
			m.Title = "万兽鼎任务暂未开放"
			m.Options = []MenuOption{textOpt("说说话"), textOpt("算了")}
			m.Actions = []MenuAction{talk, none}
			return m
		}
		m.Title = "要领取万兽鼎任务吗？（一轮 4 个魔念）"
		m.Options = []MenuOption{
			{Type: "text", Text: "领取万兽鼎任务（" + first.Monster + "）", State: 1},
			textOpt("说说话"), textOpt("算了"),
		}
		m.Actions = []MenuAction{
			{Kind: "quest_accept", Args: []interface{}{first.ID}},
			talk, none,
		}
		return m
	}

	// 进行中：击杀由战斗收场自动结算并推进，不再需要手动提交。
	stage, ok := WanshouStageByID(st.WanshouQuestID)
	if !ok {
		m.Title = "万兽鼎任务状态异常，请重新登录"
		m.Options = []MenuOption{textOpt("说说话"), textOpt("算了")}
		m.Actions = []MenuAction{talk, none}
		return m
	}
	idx := WanshouStageIndex(stage.ID)
	m.Title = "万兽鼎任务进行中（第 " + itoaI32(int32(idx+1)) + "/4 个）：击败" + stage.Monster
	m.Options = []MenuOption{
		{Type: "text", Text: "继续万兽鼎任务（" + stage.Monster + "）", State: 2},
		textOpt("说说话"), textOpt("算了"),
	}
	m.Actions = []MenuAction{
		{Kind: "quest_accept", Args: []interface{}{stage.ID}},
		talk, none,
	}
	return m
}

// wanshouMonsterMenu 生成四魔念菜单：只有当前任务目标才给「挑战」入口。
func wanshouMonsterMenu(st *PlayerState, id int32, n NPC, stage WanshouStage) NPCMenu {
	m := NPCMenu{NPCID: id, Name: n.Name, Title: n.Title, Icon: n.Icon}
	textOpt := func(text string) MenuOption {
		return MenuOption{Type: "text", Text: text, State: 0}
	}
	dialog := getDialogOrDefault(n.Name, "杂念丛生，游鼎而出。")
	talk := MenuAction{Kind: "talk", Args: []interface{}{dialog}}
	none := MenuAction{Kind: "nothing"}

	if st == nil || st.WanshouQuestID != stage.ID {
		m.Title = "它不是你要找的目标"
		m.Options = []MenuOption{textOpt("说说话"), textOpt("算了")}
		m.Actions = []MenuAction{talk, none}
		return m
	}
	m.Title = "要挑战「" + n.Name + "」吗？"
	m.Options = []MenuOption{
		textOpt("挑战 " + n.Name), textOpt("说说话"), textOpt("算了"),
	}
	m.Actions = []MenuAction{
		{Kind: "wanshou_fight", Args: []interface{}{stage.ID}},
		talk, none,
	}
	return m
}

// menuForSession 返回某 NPC 对当前玩家应显示的菜单：动态 NPC 实时重建，
// 其它 NPC 走全局缓存/静态构造。
func menuForSession(sess *session, npcID int32) (NPCMenu, bool) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return NPCMenu{}, false
	}
	d, derr := LoadNPCData()
	if derr == nil {
		if n, found := d.NPCByID(npcID); found && IsDynamicMenuNPC(n) {
			return NPCMenuForPlayer(sess.actor.State, npcID, n), true
		}
	}
	if m, ok := MenuForNPC(npcID); ok {
		return m, true
	}
	if derr == nil {
		if n, found := d.NPCByID(npcID); found {
			return NPCMenuFor(npcID, n), true
		}
	}
	return NPCMenu{}, false
}

// getDialogOrDefault 获取 NPC 对话，如果为空则返回默认文本。
func getDialogOrDefault(npcName, defaultText string) string {
	dialog := GetNPCDialog(npcName)
	if dialog == "" {
		return defaultText
	}
	return dialog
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

// RemoveNPCMenu 删除临时 NPC 的菜单登记。退本成功后调用：重复点击只会走
// HandleClickNPC 的兜底话术，不会再触发切图/648，保证临时入口幂等。
func RemoveNPCMenu(id int32) {
	menuMu.Lock()
	delete(menuTable, id)
	menuMu.Unlock()
}

// pushSceneNPCs 的实现：先推 player_detail + add_npc + player_info + 金名，
// 每个 NPC 登记菜单。由 login.go 的占位方法调用。
func (s *Server) pushSceneNPCsImpl(sess *session, sceneID int32) {
	list := NPCsInScene(sceneID)
	uid := uint32(0)
	px, py := int32(0), int32(0)
	hasPlayer := false
	if sess.actor != nil && sess.actor.State != nil {
		uid = sess.actor.State.UID
		px, py = sess.actor.State.PosX, sess.actor.State.PosY
		hasPlayer = true
	}
	log.Printf("npcs: pushSceneNPCs uid=%d scene=%d 静态NPC=%d", uid, sceneID, len(list))
	// 副本场景里与流程动态实体同格的静态 BOSS 不再下发：两份模型叠在同一格，
	// 静态那份没有菜单、点不到，只挡住可交互的动态实体（2026-12-15 玩家反馈）。
	// 只有 sub_type=副本 的条目参与去重，普通世界 NPC 不受影响。
	stageCoords := ShajieStageOccupiedCoords(sceneID)
	for i, n := range list {
		if stageCoords != nil && n.SubType == "副本" && stageCoords[[2]int32{n.X, n.Y}] {
			log.Printf("npcs: 跳过副本静态NPC scene=%d name=%q pos=(%d,%d)——同格已有流程动态实体",
				sceneID, n.Name, n.X, n.Y)
			continue
		}
		id := NPCEntityID(sceneID, i)
		s.sendPacket(sess, BuildPlayerDetail(id, n.Icon, PlayerDetailVersion, 1, n.Name, n.Title, "", 1, 1))
		// 所有 NPC 统一正面朝前（NpcDefaultDir，见常量注释）；
		// 单朝向静态模型只认 dir=0（见 singleDirIcons 注释），传朝向会取帧越界不显示。
		npcDir := NpcDefaultDir
		if IsSingleDirIcon(n.Icon) {
			npcDir = 0
		}
		addPkt := BuildAddNPC(id, n.Icon, n.Name, n.X, n.Y, n.Title, npcDir)
		// 诊断：把 add_npc 的实际字节打出来，用于核对客户端收到的 id/坐标。
		// 真机 2026-12-07 药店老板不在屏幕上，需要确证是"服务端发的"还是
		// "客户端按本地表覆盖"——这条日志是唯一的直接证据。
		log.Printf("npcs: add_npc scene=%d id=%d npc_id=%d pos=(%d,%d) name=%q hex=%x",
			sceneID, id, n.NpcID, n.X, n.Y, n.Name, addPkt)
		s.sendPacket(sess, addPkt)
		s.sendPacket(sess, BuildPlayerInfoFull(id, 0, n.Title, n.Name, 0))
		s.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
		menu := NPCMenuFor(id, n)
		menuMu.Lock()
		menuTable[id] = menu
		menuMu.Unlock()
	}
	// 副本内动态实体（任务链阶段引擎）在本图 NPC 推完之后生成：
	// 进本 / 战斗回场 / 重登都走 pushSceneNPCs，这里是唯一的生成时点。
	if s.ShajieStageSceneEntered != nil && sess.actor != nil && sess.actor.State != nil {
		s.ShajieStageSceneEntered(sess.actor.State.UID, sceneID)
	}
	// 成汤之乱妖仆补推（常驻世界 boss）：进妖仆所在图时补发实体
	//（配置未命中时为空操作；菜单已在启动时注册）。
	s.chengtangPushForScene(sess, sceneID)
	// 主线战斗实体：进场景/战斗回场/重登都是同一个生成时点，
	// 玩家接完「降服小妖」走到场景里就能看见可点击的怪。
	if sess.actor != nil && sess.actor.State != nil {
		s.questFightSpawn(sess, sess.actor.State)
	}
}

// BuildNPCTalk 构造 pid=327 npc_talk（单页）。
func BuildNPCTalk(icon int32, name, title, msg string) []byte {
	return BuildNPCTalkPages([]NPCTalkPage{{Icon: icon, Name: name, Title: title, Msg: msg}})
}

// NPCTalkPage 是 327 的一页对白。协议要求每页独立携带说话人头像/名字/头衔
// （msg_talk_page_s{icon:i32, char_name:str, char_title:str, msg:str}，
// 见 stub_login.py build_npc_talk 与客户端 net/npc.lua.dec 的 add_message）——
// 每页说话人可以不同，对话因此能逐条在"NPC 说 / 玩家说"之间切换。
type NPCTalkPage struct {
	Icon  int32
	Name  string
	Title string
	Msg   string
}

// BuildNPCTalkPages 构造 pid=327 npc_talk（多页）。
// 注意：icon/name/title 必须放在每页循环内。旧实现只发一份导致多页时
// 客户端按页结构解码越界（真机 0xC0000005），当时被迫把全部台词合并单页，
// 对话框才变成"所有台词一坨"。
func BuildNPCTalkPages(pages []NPCTalkPage) []byte {
	if len(pages) == 0 {
		pages = []NPCTalkPage{{}}
	}
	p := u32LE(327)
	p = append(p, i32LE(1)...)                  // talkid
	p = append(p, u32LE(uint32(len(pages)))...) // pages
	for _, pg := range pages {
		p = append(p, i32LE(pg.Icon)...)
		p = append(p, strLE(pg.Name)...)
		p = append(p, strLE(pg.Title)...)
		p = append(p, strLE(pg.Msg)...)
	}
	return p
}

// HandleClickNPC 处理 pid=36：点击 NPC -> 326 菜单。
func (s *Server) HandleClickNPC(sess *session, npcID int32) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	m, ok := menuForSession(sess, npcID)
	if !ok {
		// 菜单表未登记且数据里也没有这个 NPC：给一句兜底话术。
		s.sendPacket(sess, BuildNPCTalk(10001, "", "", "你好，这是本地 Go 服务端的 NPC。"))
		return
	}
	// 主线任务接/交：姬发这类世界 NPC 走的是静态/兜底菜单，本身没有主线项，
	// 这里按当前任务状态动态合并「接受【…】/完成【…】」（2026-12-11 用户反馈
	// 点击武王完成不了任务：该注入此前从未接入）。
	// P1 起一个 NPC 可能同时挂多条任务（324 节点只有 276 个 NPC），必须聚合，
	// 否则点开 NPC 只看得到链上第一条。
	if d, derr := LoadNPCData(); derr == nil {
		if n, found := d.NPCByID(npcID); found {
			if qs := questsOnNPC(sess.actor.State, n.Scene, n.Name); len(qs) > 0 {
				m = mergeQuestMenu(m, questEngineNPCMenuMulti(sess.actor.State, npcID, n, qs))
			}
		}
	}
	// 每次点击都存快照（不再只限动态 NPC）：331 回查的 index 必须与**本次**
	// 下发的菜单一致；任务状态变化会让主线选项增减，全局缓存会 index 漂移。
	sess.menuSnapshot = m
	sess.menuSnapshotNPC = npcID
	// 记录当前连接的菜单上下文（含 npc id），供 331 回查。
	if sess.menuNPC == 0 {
		sess.menuNPC = npcID
	}
	s.sendPacket(sess, BuildMenu(npcID, m.Name, m.Title, m.Options, m.Icon))
}

// HandleMenuReturn 处理 pid=331：菜单返回。index 从 1 开始（Python 踩坑）。
func (s *Server) HandleMenuReturn(sess *session, npcID, index int32) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	// 动态 NPC 优先用点击时的 session 快照；静态 NPC（含杀劫临时出口）
	// 仍走全局缓存，缓存被 RemoveNPCMenu 删除后按数据重建/找不到即返回。
	m := NPCMenu{}
	if sess.menuSnapshotNPC == npcID && len(sess.menuSnapshot.Options) > 0 {
		m = sess.menuSnapshot
	} else {
		var ok bool
		m, ok = MenuForNPC(npcID)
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
	}
	if index < 1 || int(index) > len(m.Actions) {
		return
	}
	act := m.Actions[index-1]
	st := sess.actor.State
	// 序章拦截优先于通用动作：M002「拔出轩辕古剑」的目标是静态 NPC 轩辕，
	// 通用菜单走 talk（普通台词），永远轮不到 newbie_talk。这里先按 NPC 名
	// 试 NewbieTalk——匹配当前序章 talk 步骤目标就播剧情对白并推进；返回
	// false（非序章目标）继续走通用动作，对普通 NPC 零影响。
	if act.Kind == "talk" && s.NewbieTalk(sess, m.Name) {
		return
	}
	// 序章 talk 步骤目标 NPC 的「传送类」选项也先走剧情对话：M014 车夫任务要求
	// 先听车夫交代再去轩辕坟，玩家直接点「去轩辕坟」会跳过推进、人到了轩辕坟
	// 而任务还指回安阳车夫（可复现的卡任务）。NewbieTalk 命中后由步骤的
	// next_scene 负责把玩家送到任务指定落点，行为仍符合剧情。
	if act.Kind == "teleport" && s.NewbieTalk(sess, m.Name) {
		return
	}
	switch act.Kind {
	case "teleport":
		if len(act.Args) < 3 {
			return
		}
		sid, _ := act.Args[0].(int32)
		gx, _ := act.Args[1].(int32)
		gy, _ := act.Args[2].(int32)
		// 切场景必须走 reenterScene 的**完整**重建序列：
		//   28 enter_scene / 284 hero_prop / 290 player_detail
		//   → 600ms（客户端建 player_prop_cache）
		//   → 17 add_player / 284 rebind / 82 player_info
		//   → pushSceneNPCs / 406 宠物栏 / 365 物品回放 / 其他玩家补推
		//   并同步 World.LeaveScene+JoinScene 与队伍成员快照，最后落盘坐标。
		//
		// 【历史 bug（真机：车夫「去安阳」卡在 loading，2026-12-07）】这里原来只发
		// pid=28 + pushSceneNPCs。客户端虽然切了场景，但**没有自己的 role 实体**——
		// 表现就是加载条不动、看不到角色、也无法移动（同一坑在 login.go:684-689 有
		// 注释记录，战斗回城/组队召回早已改走 reenterScene，只有 NPC 传送漏了）。
		// 另外本函数跑在**连接 goroutine**（handleLogin 的 331 分支），直写
		// st.SceneID/PosX/PosY 会与 actor goroutine 的移动落点（37/498）竞态，
		// 必须投递给玩家自己的 actor 执行。
		if !s.ReenterSceneFor(st.UID, sid, gx, gy) {
			log.Printf("npc: uid=%d 传送 scene=%d pos=(%d,%d) 投递失败（actor 已关闭或 In 队列满）",
				st.UID, sid, gx, gy)
		}
	case "talk":
		text := ""
		if len(act.Args) > 0 {
			text, _ = act.Args[0].(string)
		}
		// 使用 NPC 自己的头像，而不是硬编码的镇国府角色头像（10001）
		s.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, text))
	case "quest_accept", "quest_finish":
		// 面板交给 Task 7 的 488/489 真接/交；这里只发 473/474 面板。
		taskID := "stub_test_mission_1"
		if len(act.Args) > 0 {
			taskID, _ = act.Args[0].(string)
		}
		// 万兽鼎任务：正文用阶段 desc，头像用灵兽仙子自己的 icon。
		if stage, ok := WanshouStageByID(taskID); ok {
			pid := uint32(473)
			if act.Kind == "quest_finish" {
				pid = 474
			}
			content := stage.Desc + "#r任务奖励：完成一轮可获得大量灵兽经验。"
			s.sendPacket(sess, BuildShowQuestPanelContent(pid, taskID, content, m.Name, m.Icon, npcID))
			break
		}
		// 正文显示任务名+当前步骤目标，绝不把任务代码（jq_newM017）展示给玩家；
		// 头像用 NPC 自己的 icon，不再硬编码 10001（2026-12-11 用户反馈）。
		content := s.questPanelContent(st, taskID)
		if act.Kind == "quest_accept" {
			s.sendPacket(sess, BuildShowQuestPanelContent(473, taskID, content, m.Name, m.Icon, npcID))
		} else {
			s.sendPacket(sess, BuildShowQuestPanelContent(474, taskID, content, m.Name, m.Icon, npcID))
		}
	case "escort_panel":
		// 灵隐「领取护送任务」：发 1481 + 1482 打开护送面板。
		s.pushEscortPanel(sess)
	case "escort_xgsh":
		// 灵隐「星灵护送」：接 xgshM001（不占每日 2 次额度）。
		s.HandleEscortXgshAccept(sess)
	case "zhanmo_fight":
		// 斩妖怪战斗入口：只有接过斩妖任务才开打（记功仍只算触发者，S4）
		if st.QuestID == "zhixian_zyM001" {
			s.startFightFromNPC(sess, true)
		} else {
			s.sendPacket(sess, BuildNPCTalk(10001, "", "", "这里已经没有可斩的妖了。"))
		}
	case "wanshou_fight":
		// 万兽鼎任务魔念：服务端再校验一次阶段，只有当前目标可开打。
		stageID := ""
		if len(act.Args) > 0 {
			stageID, _ = act.Args[0].(string)
		}
		s.startWanshouFight(sess, stageID)
	case "chengtang_fight":
		// 成汤之乱挑战入口：门槛/选档/整队拉战都收在 chengtang.go。
		spotIndex := -1
		if len(act.Args) > 0 {
			if v, ok := act.Args[0].(int32); ok {
				spotIndex = int(v)
			}
		}
		s.startChengtangFight(sess, spotIndex)
	case "fight":
		s.startFightFromNPC(sess, false)
	case "shajie_query":
		// 杀劫副本信息：回 651 副本列表。面板打开由客户端 btn_detail 触发，
		// 服务端无对应 S2C，只回数据（见 shajie_entry.go 文件头）。
		s.replyShajieInfoFromMenu(sess)
	case "shajie_enter":
		// 组队进本入口：走 VoteManager 起票（>=2 人），不碰 handlers/vote.go。
		// 995 广播属 E3，由对方补齐。
		s.startShajieVoteFromMenu(sess, st, m.Name, m.Icon, act.Args)
	case "shajie_leave":
		// 临时离开入口：复用 main 注入的 658 GroupLeaveHook 同一套逻辑，
		// 回副本 ExitPos 并清理持久化副本状态；hook 未接线时静默跳过。
		// 已在副本外（副本名已清空）时忽略：重复点击的旧快照不应再触发一次退本/648。
		if st.ShajieCopyName == "" {
			return
		}
		if s.ShajieLeave != nil {
			s.ShajieLeave(st.UID)
		}
	case "shajie_boss_fight":
		// 副本内 BOSS NPC：只有当前关卡的目标才开战（flow 校验 step/boss）。
		bossName := ""
		if len(act.Args) > 0 {
			bossName, _ = act.Args[0].(string)
		}
		ok := s.ShajieBossFight != nil && s.ShajieBossFight(st.UID, bossName)
		if !ok {
			hint := "当前无需挑战它，先完成前面的关卡。"
			if s.ShajieBossHint != nil {
				if custom := s.ShajieBossHint(st.UID, bossName); custom != "" {
					hint = custom
				}
			}
			// 使用 NPC 自己的头像，而不是硬编码的镇国府角色头像（10001）
			s.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, hint))
		}
	case "shop":
		// 打开 NPC 商店：下发 804 商品列表，客户端自动打开商店面板。
		if shop := NPCShopForName(m.Name); shop != nil {
			s.sendPacket(sess, BuildNPCGoodsList(npcID, shop))
		}
	case "answer_start":
		// 每日答题入口（纪灵）：校验等级与剩余次数后下发第一题菜单。
		s.handleAnswerStart(sess, m)
	case "answer":
		// 每日答题四选一：判对错、记 ActivityProgress(42,1)、推进下一题或收尾。
		var qNum, chosen int32
		if len(act.Args) >= 2 {
			qNum, _ = act.Args[0].(int32)
			chosen, _ = act.Args[1].(int32)
		}
		s.handleAnswerChoice(sess, m, qNum, chosen)
	case "start_xuanguan":
		// 无极玄关挑战入口：先判断每日次数，0 次直接提示，避免打开无用面板。
		if can, _ := CheckXuanGuanDailyLimit(st); !can {
			s.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, "今日挑战次数已用完，请明天再来。"))
			break
		}
		// rpc_client_show_challenge_panel(ctx, level, best_level, total_level, exp, rewards)
		s.sendXuanGuanPanel(sess)
	case "shajie_stage_entity":
		// 副本内动态实体（任务链阶段引擎生成）：第一项动作由 handlers 阶段引擎判定。
		entityID, action := int32(0), ""
		if len(act.Args) > 0 {
			entityID, _ = act.Args[0].(int32)
		}
		if len(act.Args) > 1 {
			action, _ = act.Args[1].(string)
		}
		if s.ShajieStageEntityAction == nil || !s.ShajieStageEntityAction(st.UID, entityID, action) {
			s.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, "", "现在还不能这样做。"))
		}
	case "quest_fight":
		// 主线战斗实体「动手」：只有当前步骤确实是要打的怪、且玩家在任务场景才开战，
		// 防止点了别的任务残留在屏上的实体（2026-12-14：暗雷改实体）。
		_, _, step, ok := questFightCurrentStep(st)
		if !ok || !questFightIsEntity(npcID) {
			s.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, "", "现在还不是动手的时候。"))
			break
		}
		if step.Scene != 0 && step.Scene != st.SceneID {
			s.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, "", "回到任务地点再动手。"))
			break
		}
		s.startQuestFight(sess, st, step)
	case "newbie_fight":
		// 序章动态 NPC「动手」：按当前 fight/count 步骤配置开战（M005 抓宝宝 / M006 抓蛇）。
		// npcID - newbieNPCEntityBase = 实体 slot（抓蛇环逐条打死记账）；静态目标为 0。
		slot := npcID - newbieNPCEntityBase
		if slot < 0 {
			slot = 0
		}
		// newbieFightStep 返回 nil 说明该步骤不允许开战——静默忽略（动手选项只挂在战斗目标上）。
		if step := newbieFightStep(st); step != nil {
			s.newbieStartFight(sess, st, step, slot)
		} else {
			s.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, "", "现在还不是动手的时候。"))
		}
	case "newbie_talk":
		// 序章动态 NPC「交谈」：播全量对白并推进步骤/环（M001 与伯鉴之魂交谈等）。
		// NewbieTalk 返回 false 说明该 NPC 不是当前步骤目标——静默忽略，
		// 不走普通对话（交谈选项只挂在序章目标 NPC 的菜单上）。
		s.NewbieTalk(sess, m.Name)
	case "newbie_quiz":
		// 序章 M013 宋异人教诲答题：菜单选项（1-based）存在 Args[0]，交给
		// NewbieQuizAnswer 判对错、发下一题；答满 10 题推进到下一环。
		// 【2026-12-11 真机】此前没有这个分支：答题菜单能弹出，但点选项后
		// 331 落到 switch 无匹配静默返回，玩家永远答不完 M013（用户反馈
		// 「异人教诲无法完成」的直接原因）。
		if len(act.Args) > 0 {
			choice, _ := act.Args[0].(int32)
			log.Printf("newbie_quiz: uid=%d menu=%d index=%d choice=%d", st.UID, npcID, index, choice)
			s.NewbieQuizAnswer(sess, choice)
		}
	case "nothing":
		// 不做任何事
	}
	_ = st
}

// startFightFromNPC NPC 菜单触发战斗（S3-5）：取触发者所在队伍，筛出同场景、
// 在线、正常状态（非暂离）、未在战斗中的成员一并参战。触发者永远排第一，
// 保证 slot0 站位与单人时一致；非队员/单人队至少含自己，仍照常开战。
func (s *Server) startFightFromNPC(sess *session, zhanmo bool) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	// 已在战斗中不得重复开战。
	if s.IsInBattle(st.UID) {
		return
	}
	uids := s.partyMemberUIDs(sess)
	parts := make([]int32, 0, len(uids))
	for _, u := range uids {
		parts = append(parts, int32(u))
	}
	s.StartPartyFight(sess, parts, buildFightEnemies(zhanmo), FightOpts{Zhanmo: zhanmo})
}

// partyMemberUIDs 取触发者所在队伍中可参战的成员：同场景、在线、正常状态
// （非暂离）、未在战斗中。触发者永远排第一，保证 slot0 站位与单人时一致。
func (s *Server) partyMemberUIDs(sess *session) []uint32 {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return nil
	}
	st := sess.actor.State
	uids := []uint32{st.UID}
	if s.Teams == nil {
		return uids
	}
	team := s.Teams.ByUID(st.UID)
	if team == nil {
		return uids
	}
	for _, id := range s.Teams.MemberUIDs(st.UID) {
		if id == st.UID {
			continue
		}
		// 暂离不拉；不在队伍/状态异常同样跳过。
		if ms, ok := s.Teams.MemberStateOf(id); !ok || ms != TeamMemberNormal {
			continue
		}
		if s.World == nil {
			continue
		}
		other := s.World.ByUID(id)
		if other == nil || other.State == nil || other.State.SceneID != st.SceneID {
			continue
		}
		if s.IsInBattle(id) {
			continue
		}
		// 活跃连接才有 session；掉线/未登录成员不拉。
		if s.lookupSession(id) == nil {
			continue
		}
		uids = append(uids, id)
	}
	return uids
}

// buildWanshouEnemies 构造万兽鼎任务的敌方阵容，人数与成汤之乱一致：
// 本体 1 只（Order 13）+ 2×队伍人数 只爪牙（Order 14 起顺排，上限同成汤）。
// 名字/形象取 npcs.json 的魔念配置；没有独立爪牙配置，爪牙用「魔念残念」
// 同形象，血量按本体一半（真机后再按阶段调难度）。
func buildWanshouEnemies(stage WanshouStage, players int) []*FightEnemy {
	if players <= 0 {
		players = 1
	}
	if players > 6 {
		players = 6
	}
	name, shape := stage.Monster, int32(24001)
	if d, err := LoadNPCData(); err == nil {
		if n, ok := d.NPCByID(stage.NPCID); ok {
			name, shape = n.Name, n.Icon
		}
	}
	boss := &FightEnemy{
		ID: fightEnemyBase, Name: name, Shape: shape,
		HP: fightEnemyHP, MaxHP: fightEnemyHP, MP: fightEnemyHP / 2, MaxMP: fightEnemyHP / 2,
		Order: 13,
	}
	out := []*FightEnemy{boss}
	minionCount := 2 * players
	if minionCount > int(chengtangMaxMinions) {
		minionCount = int(chengtangMaxMinions)
	}
	for i := 0; i < minionCount; i++ {
		out = append(out, &FightEnemy{
			ID: fightEnemyBase + 1 + int32(i), Name: name + "残念", Shape: shape,
			HP: fightEnemyHP / 2, MaxHP: fightEnemyHP / 2,
			MP: fightEnemyHP / 4, MaxMP: fightEnemyHP / 4,
			Order: 14 + int32(i),
		})
	}
	return out
}

// startWanshouFight 从魔念 NPC 菜单开战：只允许当前任务阶段的目标开打。
func (s *Server) startWanshouFight(sess *session, stageID string) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	stage, ok := WanshouStageByID(stageID)
	if !ok {
		return
	}
	if st.WanshouQuestID != stage.ID {
		icon, name, title := int32(10001), stage.Monster, ""
		if d, err := LoadNPCData(); err == nil {
			if n, ok := d.NPCByID(stage.NPCID); ok {
				icon, name, title = n.Icon, n.Name, n.Title
			}
		}
		s.sendPacket(sess, BuildNPCTalk(icon, name, title, "它不是你要找的目标。"))
		return
	}
	if s.IsInBattle(st.UID) {
		return
	}
	uids := s.partyMemberUIDs(sess)
	parts := make([]int32, 0, len(uids))
	for _, u := range uids {
		parts = append(parts, int32(u))
	}
	s.StartPartyFight(sess, parts, buildWanshouEnemies(stage, len(parts)), FightOpts{
		Mode:         FightModeWanshou,
		WanshouStage: stage.ID,
	})
}

// BuildShowQuestPanel 构造 473/474 任务面板。
// 协议（rpc.cfg 473/474，arg_count:7）客户端解包 6 参：
// [str task_id][str content][i32 isleader][str name][i32 icon][i32 npcid]。
// 旧实现漏发 isleader 且字段错位（name 顶到 isleader 位），客户端 read_string
// 读到错位长度（38.5 亿）越界崩溃（真机 14:05 铁匠铺领取任务闪退，minidump
// C0000005 网络协议错误）。isleader 客户端未使用（task.lua 硬编码 false），
// 补 0 占位。
func BuildShowQuestPanel(pid uint32, taskID, name string, icon, npcID int32) []byte {
	// 正文不再拼接 taskID（会显示成 jq_newM017 这种任务代码）。
	return BuildShowQuestPanelContent(pid, taskID, "任务奖励如下。", name, icon, npcID)
}

// questPanelContent 生成 473/474 任务面板正文：
//   - QuestEngine 主线：任务名 + 当前步骤目标；
//   - 其它任务：通用文案。
//
// 任何情况下都不把 task_id（jq_newM017 这类代码）贴给玩家看。
func (s *Server) questPanelContent(st *PlayerState, taskID string) string {
	q, ok := QuestByID(taskID)
	if !ok || q == nil || q.Name == "" {
		return "任务奖励如下。"
	}
	desc := ""
	if st != nil && st.ActiveQuestID == q.ID && len(q.Steps) > 0 {
		idx := int(st.QuestStepIndex)
		if idx < 0 || idx >= len(q.Steps) {
			idx = 0
		}
		desc = q.Steps[idx].Hint
	}
	if desc == "" {
		desc = q.Name
	}
	return q.Name + "#r" + desc
}

// BuildShowQuestPanelContent 构造 473/474 任务面板（正文由调用方给）。
// 万兽鼎任务用阶段 desc，其它任务沿用「任务：<id>」。
func BuildShowQuestPanelContent(pid uint32, taskID, content, name string, icon, npcID int32) []byte {
	p := u32LE(pid)
	p = append(p, strLE(taskID)...)
	p = append(p, strLE(content)...)
	p = append(p, i32LE(0)...) // isleader（客户端未使用，占位）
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
