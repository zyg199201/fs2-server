package questgen

// config.go —— 章回 → 锚定场景 / 等级门槛（P1 Task 3）。
//
// 客户端任务表没有「任务区域」，章回与场景的对应关系是人工判定的地图知识：
// 一章在安阳/朝歌/轩辕坟，二章在西岐与东海，三章在陈塘关/首阳山/绝龙岭，
// 四章在崇城/岐山一线。锚定场景决定「任务使者」落在哪座城，从而保证
// 每个节点都有玩家点得到的 NPC。

// ChapterCfg 是一个章回的锚定信息。
type ChapterCfg struct {
	Chapter    string // 归一后的章回全名（与 Node.Chapter 完全一致）
	Anchor     int32  // 锚定场景
	LevelReq   int32  // 接取等级
	JingjieReq int32  // 接取境界
}

// chapterTable 按推进顺序列出全部 16 个章回。
var chapterTable = []ChapterCfg{
	{"【一章一回】商纣无道民生怨", 1001, 1, 1},
	{"【一章二回】伯邑考为情赴商", 1005, 5, 1},
	{"【一章三回】轩辕坟子牙焚妖", 1003, 8, 1},
	{"【二章一回】锄奸反商劫法场", 1005, 12, 2},
	{"【二章二回】妲己怒伤西岐城", 1002, 15, 2},
	{"【二章二回】哪咤闹东海", 1006, 15, 2},
	{"【二章三回】明大义文王逐子", 1002, 18, 2},
	{"【三章一回】陈塘关哪吒重生", 1006, 22, 3},
	{"【三章二回】渭水文王聘子牙", 1007, 25, 3},
	{"【三章三回】斩候虎侯爷托孤", 1008, 28, 3},
	{"【三章四回】拜相父武王即位", 1002, 30, 3},
	{"【四章一回】姜子牙冰冻岐山", 1009, 33, 4},
	{"【四章二回】姜子牙一上昆仑", 1011, 36, 4},
	{"【四章三回】四圣西岐会子牙", 1002, 40, 4},
	{"【四章四回】姜子牙冰冻岐山", 1009, 45, 5},
	{"【四章五回】西岐迎战四天王", 1002, 50, 5},
}

// ChapterConfigs 返回全部章回配置（副本，调用方可安全修改）。
func ChapterConfigs() []ChapterCfg {
	out := make([]ChapterCfg, len(chapterTable))
	copy(out, chapterTable)
	return out
}

// ChapterOf 按章回全名查配置。
func ChapterOf(chapter string) (ChapterCfg, bool) {
	for _, c := range chapterTable {
		if c.Chapter == chapter {
			return c, true
		}
	}
	return ChapterCfg{}, false
}
