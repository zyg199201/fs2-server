package fs2server

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	worldpkg "fs2server/internal/world"
	"io/fs"
	"log"
	"math"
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
		npcData, npcErr = loadNPCDataFromFS(assets.EmbedAll)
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
	return npcEntityIDFromList(NPCsInScene(sceneID), sceneID, index)
}

func npcEntityIDFromList(list []NPC, sceneID int32, index int) int32 {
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
		dialog := worldpkg.GetNPCDialog(name)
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
		dialog := worldpkg.GetNPCDialog(name)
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
		dialog := worldpkg.GetNPCDialog(name)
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
	dialog := worldpkg.GetNPCDialog(npcName)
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

// pushSceneNPCs 的实现：按玩家当前视野同步静态 NPC（增量 add_npc/41），
// 每个新进入视野的 NPC 登记菜单。由 login.go 的占位方法调用。
func (svc *NPCService) pushSceneNPCsImpl(sess *session, sceneID int32) {
	uid := uint32(0)
	px, py := int32(0), int32(0)
	hasPlayer := false
	if sess.actor != nil && sess.actor.State != nil {
		uid = sess.actor.State.UID
		px, py = sess.actor.State.PosX, sess.actor.State.PosY
		hasPlayer = true
	}
	visible := countNPCsInView(NPCsInScene(sceneID), sceneID, px, py)
	log.Printf("npcs: pushSceneNPCs uid=%d scene=%d 静态NPC=%d 视野内=%d",
		uid, sceneID, len(NPCsInScene(sceneID)), visible)
	// 切图/重登/战斗回场时客户端场景已重建：reset=true 清空服务端可见集合，
	// 重推视野内 NPC（不再全量灌 101 个 NPC ×4 帧）。
	svc.syncSceneNPCView(sess, sceneID, px, py, true, hasPlayer)
	// 副本内动态实体（任务链阶段引擎）在本图 NPC 推完之后生成：
	// 进本 / 战斗回场 / 重登都走 pushSceneNPCs，这里是唯一的生成时点。
	if svc.ShajieStageSceneEntered != nil && sess.actor != nil && sess.actor.State != nil {
		svc.ShajieStageSceneEntered(sess.actor.State.UID, sceneID)
	}
	// 成汤之乱妖仆补推（常驻世界 boss）：进妖仆所在图时补发实体
	//（配置未命中时为空操作；菜单已在启动时注册）。
	svc.Chengtang().chengtangPushForScene(sess, sceneID)
	// 主线战斗实体：进场景/战斗回场/重登都是同一个生成时点，
	// 玩家接完「降服小妖」走到场景里就能看见可点击的怪。
	if sess.actor != nil && sess.actor.State != nil {
		svc.Quest().questFightSpawn(sess, sess.actor.State)
	}
}

// NPC 视野矩形（格）：西岐等大城 NPC 很分散，按屏幕外留一圈余量即可，
// 避免玩家走到边缘时 NPC 在屏幕内闪现/消失，同时把 100 个 NPC 降到几个。
const (
	npcViewHalfW int32 = 60
	npcViewHalfH int32 = 44
)

func npcInView(n NPC, px, py int32) bool {
	return absI32(n.X-px) <= npcViewHalfW && absI32(n.Y-py) <= npcViewHalfH
}

func countNPCsInView(list []NPC, sceneID, px, py int32) int {
	stageCoords := ShajieStageOccupiedCoords(sceneID)
	n := 0
	for _, npc := range list {
		if stageCoords != nil && npc.SubType == "副本" && stageCoords[[2]int32{npc.X, npc.Y}] {
			continue
		}
		if npcInView(npc, px, py) {
			n++
		}
	}
	return n
}
