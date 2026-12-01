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
	// 宠物列表（每项 {"typeid": 11011}），旧档只读兼容层，新逻辑以 Summons 为准
	Pets          []map[string]interface{}
	PetIcon       int32
	FightSummonID uint32
	// 灵兽/法宝/内丹实例（T1 起为权威数据；msgpack 无 tag，老档自动零值兼容）
	Summons         []SummonInstance
	FightFabaoID    uint32
	FabaoList       []FabaoInstance
	NeidanPack      []NeidanSlot
	LongyuTimePast  uint32
	LongyuTotalTime uint32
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

// SummonInstance 灵兽实例。
// 前 34 个字段严格按 rpc.cfg class_name=summon_t（struct63）的顺序排列，
// 便于 S2C 406 打包时逐字段对齐；其后为服务端扩展字段。
type SummonInstance struct {
	// struct63 summon_t 34 字段
	SummonID   uint32 // summid 实例 id
	TypeID     uint32 // typeid 配置 id
	Pos        int32  // 栏位下标
	LockInfo   uint32 // lockinfo
	Name       string
	Grade      uint32
	Life       uint32
	Grow       uint32
	Exp        uint32
	HP         uint32
	MaxHP      uint32
	MP         uint32
	MaxMP      uint32
	Att        uint32
	Spe        uint32
	Def        uint32
	QiangDi    uint32
	QiangShui  uint32
	QiangHuo   uint32
	QiangFeng  uint32
	KangDi     uint32
	KangShui   uint32
	KangHuo    uint32
	KangFeng   uint32
	TattooID   uint32 // tattooId
	TattooTO   uint32 // tattooTO
	Jingjie    uint32
	FightPoint uint32
	PhyBaoji   uint32 // phy_baoji
	MagicBaoji uint32 // magic_baoji
	Resid      uint32
	Qinmi      uint32
	OldTypeID  uint32 // old_type_id
	Rarity     uint32

	// 服务端扩展：struct66 summon_skill_t 三数组 + 内丹槽 + 养成等级
	Level        uint32
	Skills       []string
	SkillLib     []string
	TalentSkills []string
	Neidans      []NeidanSlot
}

// FabaoInstance 法宝实例。Name 为法阵名（fabao_set_chant 修改）。
type FabaoInstance struct {
	FabaoID uint32 // 实例 id
	TypeID  uint32 // 配置 id
	Pos     int32  // 栏位下标
	Name    string // 法阵名
	Jingjie uint32
	Fazhen  []FazhenSlot
	Props   map[int32]int32
}

// FazhenSlot 法宝法阵槽：Index 为法阵下标，Props 为属性 kv。
type FazhenSlot struct {
	Index int32
	Props map[int32]int32
}

// NeidanSlot 内丹实例/槽位。OwnerID=-1 表示挂在英雄身上，否则为灵兽实例 id。
type NeidanSlot struct {
	ID      uint32
	TypeID  uint32
	OwnerID int32
	Pos     int32
	Exp     uint32
	Level   uint32
	SType   string
}

// 默认灵兽/法宝配置 id：info_summon_prop.lua.dec[11011]、
// info_fabao_config.lua.dec[101]（降魔杵）。
const (
	defaultSummonTypeID uint32 = 11011
	defaultFabaoTypeID  uint32 = 101
)

// Normalize 修正旧档缺字段与运行期脏数据（对齐 Python 进图时的校正）：
//   - scene/pos 零值兜底为 1001/(100,100)
//   - 境界按等级校正（早期升级只加了等级，没同步境界）
//   - 技能列表去空、去重
//   - 灵兽/法宝实例缺字段时按配置起步（旧档 Pets 只读迁移）
//   - 出战 id 指向不存在的实例时清零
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

	// 老档没有实例列表：Pets 是 parsePets 的只读兼容层，按其中的 typeid
	// 生成灵兽实例（id 从 1 递增）；完全没有宠物时用建号赠送的默认灵兽。
	newSummons := st.Summons == nil
	newFabao := st.FabaoList == nil
	if newSummons {
		if len(st.Pets) > 0 {
			st.Summons = make([]SummonInstance, 0, len(st.Pets))
			for i, pet := range st.Pets {
				st.Summons = append(st.Summons, SummonInstance{
					SummonID: uint32(i + 1),
					TypeID:   petTypeID(pet),
					Pos:      int32(i),
					Level:    1,
					Grade:    1,
					Jingjie:  1,
				})
			}
		} else {
			st.Summons = []SummonInstance{{
				SummonID: 1,
				TypeID:   defaultSummonTypeID,
				Level:    1,
				Grade:    1,
				Jingjie:  1,
			}}
		}
	}
	if newFabao {
		st.FabaoList = []FabaoInstance{{
			FabaoID: 1,
			TypeID:  defaultFabaoTypeID,
			Jingjie: 1,
		}}
	}
	// 刚完成老档起步的实例给一个默认出战位；已有存档尊重玩家的取消出战。
	if newSummons && st.FightSummonID == 0 && len(st.Summons) > 0 {
		st.FightSummonID = st.Summons[0].SummonID
	}
	if newFabao && st.FightFabaoID == 0 && len(st.FabaoList) > 0 {
		st.FightFabaoID = st.FabaoList[0].FabaoID
	}
	if st.FightSummonID != 0 && !hasSummon(st.Summons, st.FightSummonID) {
		st.FightSummonID = 0
	}
	if st.FightFabaoID != 0 && !hasFabao(st.FabaoList, st.FightFabaoID) {
		st.FightFabaoID = 0
	}
}

// petTypeID 从 parsePets 的 {"typeid": 11011} 项中取配置 id。
// JSON 解出的数字是 float64，手工构造的 map 可能是整型，两边都兼容。
func petTypeID(pet map[string]interface{}) uint32 {
	switch v := pet["typeid"].(type) {
	case uint32:
		return v
	case uint64:
		return uint32(v)
	}
	return uint32(toInt64(pet["typeid"]))
}

func hasSummon(list []SummonInstance, id uint32) bool {
	for i := range list {
		if list[i].SummonID == id {
			return true
		}
	}
	return false
}

func hasFabao(list []FabaoInstance, id uint32) bool {
	for i := range list {
		if list[i].FabaoID == id {
			return true
		}
	}
	return false
}

// JingjieByLevel 境界按等级推算（Python jingjie_by_level 的简化版）。
// 新号 Lv60 对应境界 3（见 stub_login.py:8271），这里按每 20 级一档。
func JingjieByLevel(level uint32) uint32 {
	if level == 0 {
		return 1
	}
	return (level-1)/20 + 1
}
