package fs2server

// PlayerState 对齐 fs2_emu/accounts.py 中 characters 表字段。
// 字段命名保留原 Python 命名以便 msgpack 迁移无歧义。
type PlayerState struct {
	UID      uint32
	UMS      string
	Name     string
	ServerID int32
	Icon     int32
	Level    uint32
	JIngjie  uint32
	School   int32
	HP       uint32
	HPMax    uint32
	MP       uint32
	MPMax    uint32
	Exp      uint32
	ExpNext  uint32
	Cash     uint64
	Yuanbao  uint64
	Faction  string
	Title    string
	// Attrs 存全部战斗属性：iAttack / iDefence / iSpeed / iQianghuo / iKangshui ...
	// 与 data/prop_rule 字段一一对应。
	Attrs map[string]uint64
	// 技能 id 列表（info_skill_config）
	Skills []uint32
	// 物品 id → 数量
	Items map[string]uint32
	// 宠物列表（每项 {"typeid": 11011}）
	Pets          []map[string]interface{}
	PetIcon       int32
	FightSummonID uint32
	// 快捷栏（F1..F8）
	Shortcuts string
	// 进图坐标（对齐 characters 表 scene_id/pos_x/pos_y）。
	// 旧档缺字段零值兜底：scene=1001 / pos=(100,100)，见 normalizeState。
	SceneID int32
	PosX    int32
	PosY    int32
	// 任务状态（斩妖闭环）：当前任务 id + 击杀计数 + 目标数量。
	QuestID     string
	ZhanmoKills int32
	ZhanmoNeed  int32
	// 阵营
	Depart int32
	// 时间戳
	CreatedAt string
	LastLogin string
	// 好友系统（Task 18 使用）
	// FriendRequests: 收到但未答复的好友申请（uid → 申请者姓名）
	FriendRequests map[uint32]string
	// Friends: 已建立好友关系（uid → 备注名，无备注则等于对方姓名）
	Friends map[uint32]string
}

// Normalize 修正旧档缺字段与运行期脏数据（对齐 Python 进图时的校正）：
//   - scene/pos 零值兜底为 1001/(100,100)
//   - 境界按等级校正（早期升级只加了等级，没同步境界）
//   - 技能列表去空、去重
func (st *PlayerState) Normalize() {
	if st == nil {
		return
	}
	if st.SceneID == 0 {
		// 旧档缺字段：场景与坐标一起兜底。0 是合法坐标（地图边界），
		// 不能单独按 PosX/PosY==0 兜底，否则玩家走到边界后重登录会被
		// 错误重置到 (100,100) —— 这正是"只有第一次能回到下线坐标"的根因。
		st.SceneID = 1001
		st.PosX = 100
		st.PosY = 100
	}
	if want := JingjieByLevel(st.Level); st.JIngjie != want {
		st.JIngjie = want
	}
	seen := map[uint32]bool{}
	clean := st.Skills[:0]
	for _, id := range st.Skills {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		clean = append(clean, id)
	}
	st.Skills = clean
}

// JingjieByLevel 境界按等级推算（Python jingjie_by_level 的简化版）。
// 新号 Lv60 对应境界 3（见 stub_login.py:8271），这里按每 20 级一档。
func JingjieByLevel(level uint32) uint32 {
	if level == 0 {
		return 1
	}
	return (level-1)/20 + 1
}
