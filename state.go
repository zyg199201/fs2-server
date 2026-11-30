package fs2server

// PlayerState 对齐 fs2_emu/accounts.py 中 characters 表字段。
// 字段命名保留原 Python 命名以便 msgpack 迁移无歧义。
type PlayerState struct {
	UID       uint32
	UMS       string
	Name      string
	ServerID  int32
	Icon      int32
	Level     uint32
	JIngjie   uint32
	School    int32
	HP        uint32
	HPMax     uint32
	MP        uint32
	MPMax     uint32
	Exp       uint32
	ExpNext   uint32
	Cash      uint64
	Yuanbao   uint64
	Faction   string
	Title     string
	// Attrs 存全部战斗属性：iAttack / iDefence / iSpeed / iQianghuo / iKangshui ...
	// 与 data/prop_rule 字段一一对应。
	Attrs     map[string]uint64
	// 技能 id 列表（info_skill_config）
	Skills    []uint32
	// 物品 id → 数量
	Items     map[string]uint32
	// 宠物列表（每项 {"typeid": 11011}）
	Pets      []map[string]interface{}
	PetIcon   int32
	FightSummonID uint32
	// 快捷栏（F1..F8）
	Shortcuts string
	// 阵营
	Depart    int32
	// 时间戳
	CreatedAt string
	LastLogin string
	// 好友系统（Task 18 使用）
	// FriendRequests: 收到但未答复的好友申请（uid → 申请者姓名）
	FriendRequests map[uint32]string
	// Friends: 已建立好友关系（uid → 备注名，无备注则等于对方姓名）
	Friends        map[uint32]string
}