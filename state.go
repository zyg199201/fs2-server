package fs2server

import "math"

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

// SummonInstance 灵兽实例，必须用 NewSummonInstance 创建（保证扩展字段非 nil）。
// 前 34 个字段严格按 rpc.cfg class_name=summon_t（struct63）的顺序排列，
// 便于 S2C 406 打包时逐字段对齐；其后为服务端扩展字段。
type SummonInstance struct {
	// struct63 summon_t 34 字段
	SummonID   uint32 // summid 实例 id
	TypeID     uint32 // typeid 配置 id
	Pos        int32  // 栏位下标，从 1 起（基线 "pos": _k+1；客户端 insert_item(pos-1)）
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
	TattooID   uint32 // tattooId 纹身 id
	TattooTO   uint32 // tattooTO 纹身等级
	Jingjie    uint32
	FightPoint uint32
	PhyBaoji   uint32 // phy_baoji 物理暴击
	MagicBaoji uint32 // magic_baoji 法术暴击
	Resid      uint32 // 客户端资源 id
	Qinmi      uint32 // 亲密值
	OldTypeID  uint32 // old_type_id
	Rarity     uint32

	// 服务端扩展：struct66 summon_skill_t 三数组 + 内丹槽 + 养成等级
	Level        uint32 // 服务端养成等级（struct63 无此字段）
	Skills       []string
	SkillLib     []string
	TalentSkills []string
	Neidans      []NeidanSlot // 内丹槽
}

// FabaoInstance 法宝实例，必须用 NewFabaoInstance 创建（保证 Props/Fazhen 非 nil）。
// Name 为法阵名（fabao_set_chant 修改）。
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
// 必须用 NewFazhenSlot 创建，直接写 FazhenSlot{} 会得到不可写的 nil Props。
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
	SType   string // 内丹类型
}

// 默认灵兽/法宝配置 id：info_summon_prop.lua.dec[11011]、
// info_fabao_config.lua.dec[101]（降魔杵）。
const (
	defaultSummonTypeID uint32 = 11011
	defaultFabaoTypeID  uint32 = 101
	// 灵兽实例初始气血/法力（T7 C1）：必须从源头给非零值。战斗回合引擎的
	// 66 操作者列表按 HP<=0 过滤死亡单位，0 血灵兽永远进不了 66，
	// summonHandler 真实路径不可达；S2C 406 发的也是实例 HP，0 血会让客户端
	// 显示异常。老档已有实例由 Normalize 补齐。
	summonInitHP uint32 = 100
	summonInitMP uint32 = 50
)

// NewSummonInstance 是灵兽实例的唯一创建入口：起始等级/境界、气血/法力与内丹槽在此初始化。
func NewSummonInstance(summonID, typeID uint32) SummonInstance {
	return SummonInstance{
		SummonID: summonID,
		TypeID:   typeID,
		HP:       summonInitHP,
		MaxHP:    summonInitHP,
		MP:       summonInitMP,
		MaxMP:    summonInitMP,
		Level:    1,
		Grade:    1,
		Jingjie:  1,
		Neidans:  []NeidanSlot{},
	}
}

// NewFabaoInstance 是法宝实例的唯一创建入口：Props/Fazhen 在此初始化，
// 后续 handler 可直接对 Props 赋值而不必先 make。
func NewFabaoInstance(typeID uint32) FabaoInstance {
	return FabaoInstance{
		TypeID:  typeID,
		Jingjie: 1,
		Fazhen:  []FazhenSlot{},
		Props:   make(map[int32]int32),
	}
}

// NewFazhenSlot 创建可写的法阵槽。
func NewFazhenSlot(index int32) FazhenSlot {
	return FazhenSlot{Index: index, Props: make(map[int32]int32)}
}

// qiangAttrDefault 强系属性（iQiangfeng/iQiangdi/iQiangshui/iQianghuo）缺键
// 兜底默认值（块 H，2026-12-02 西昆仑实战保真修复）：
// 实战账号 100004 的旧存档（players/100004.msgpack）没有 iQiangfeng 键，而
// 公式求值侧缺键按 0 处理（skill_engine.resolveNumber），导致西昆仑 8 个技能
// 伤害/治疗恒为最低一档（风寒 327、逝血 982、加倍治疗 1964），与 desc 的
// #f[(#k(iQiangfeng)+3273)/3] 口径不符。客户端权威表没有这四条属性的成长
// 曲线，用户拍板按代码内测试 fixture 口径 982 兜底；数值口径集中在此，后续
// 调整只改这一处（不要散落到战斗代码）。
const qiangAttrDefault uint64 = 982

// qiangAttrKeys 需要兜底的强系属性键（四系强法）。
var qiangAttrKeys = []string{"iQiangfeng", "iQiangdi", "iQiangshui", "iQianghuo"}

// Normalize 修正旧档缺字段与运行期脏数据（对齐 Python 进图时的校正）：
//   - scene/pos 零值兜底为 1001/(100,100)
//   - 境界按等级校正（早期升级只加了等级，没同步境界）
//   - 技能列表去空、去重
//   - 强系属性键缺键兜底（iQiangfeng 等，默认 982，见 qiangAttrDefault）
//   - 灵兽/法宝实例缺字段时按配置起步（旧档 Pets 只读迁移），灵兽 0/0 血蓝补齐初始档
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

	// 强系属性键兜底（块 H）：只补**缺失**键，尊重存档已有值（0 也是玩家
	// 真实数值，不能覆盖）。Attrs 为 nil 的极老档不在这里凭空造属性表——
	// 初始属性集由建号路径（NewCharacter）负责，这里只修"有属性表但缺键"
	// 的旧档。iQiangfeng=982 会使西昆仑 8 技能数值整体上移一档（327→654 等），
	// 属预期口径变更，见设计文档块 H。
	if st.Attrs != nil {
		for _, key := range qiangAttrKeys {
			if _, ok := st.Attrs[key]; !ok {
				st.Attrs[key] = qiangAttrDefault
			}
		}
	}

	// 老档没有实例列表：Pets 是 parsePets 的只读兼容层，按其中的 typeid
	// 生成灵兽实例（id 从 1 递增）；完全没有宠物时用建号赠送的默认灵兽。
	newSummons := st.Summons == nil
	newFabaos := st.FabaoList == nil
	if newSummons {
		if len(st.Pets) > 0 {
			st.Summons = make([]SummonInstance, 0, len(st.Pets))
			for i, pet := range st.Pets {
				s := NewSummonInstance(uint32(i+1), petTypeID(pet))
				// Pos 从 1 起（基线 stub_login.py:1749 "pos": _k+1）：客户端
				// summon_main_panel.init 用 insert_item(pos-1) 插行，pos=0 会
				// 变成 insert_item(-1) 把面板初始化打断——灵兽头像点不开的根因。
				s.Pos = int32(i + 1)
				st.Summons = append(st.Summons, s)
			}
		} else {
			def := NewSummonInstance(1, defaultSummonTypeID)
			def.Pos = 1
			st.Summons = []SummonInstance{def}
		}
	}
	if newFabaos {
		fabao := NewFabaoInstance(defaultFabaoTypeID)
		fabao.FabaoID = 1
		st.FabaoList = []FabaoInstance{fabao}
	}
	// 老档已有灵兽实例可能带 0/0 血蓝（NewSummonInstance 接入前创建的）：
	// 战斗引擎按 HP<=0 视作死亡，补齐初始档让真实玩家也能正常出战。
	for i := range st.Summons {
		s := &st.Summons[i]
		if s.HP == 0 && s.MaxHP == 0 {
			s.HP, s.MaxHP = summonInitHP, summonInitHP
		}
		if s.MP == 0 && s.MaxMP == 0 {
			s.MP, s.MaxMP = summonInitMP, summonInitMP
		}
		// 老档 Pos 可能存过 0 基值（0 基时代落盘）：统一钳回 1 基，
		// 防止 summon_main_panel 的 insert_item(pos-1) 拿到 -1。
		if s.Pos <= 0 {
			s.Pos = int32(i + 1)
		}
	}
	// 刚完成老档起步的实例给一个默认出战位；已有存档尊重玩家的取消出战。
	if newSummons && st.FightSummonID == 0 && len(st.Summons) > 0 {
		st.FightSummonID = st.Summons[0].SummonID
	}
	if newFabaos && st.FightFabaoID == 0 && len(st.FabaoList) > 0 {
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
// 非正数/超过 uint32 范围的值会回绕成非法 typeid，统一回退到默认灵兽。
func petTypeID(pet map[string]interface{}) uint32 {
	switch v := pet["typeid"].(type) {
	case uint32:
		if v > 0 {
			return v
		}
	case uint64:
		if v > 0 && v <= uint64(^uint32(0)) {
			return uint32(v)
		}
	default:
		if n := toInt64(pet["typeid"]); n > 0 && n <= math.MaxUint32 {
			return uint32(n)
		}
	}
	return defaultSummonTypeID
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
