package config

// statusmap.go —— 中文状态名 → 客户端 info_fight_status addon_id 映射（M5）。
//
// 根基事实：审核表（skills.json effect_defs）用中文状态名（祭剑/蝎子蛊/…），
// 客户端 50/48 状态行的 addon_id 是英文键（lianji/xiezigu/…），composer 白名单
// 校验只认 fight_status 表的英文键。映射源 = 客户端 info_fight_status.lua.dec
// 的 name→key 全表（基线 stub_login._load_status_key_map 同款解析），生成产物
// embed/data/status_names.json（217 条，全部落在 fight_status 白名单内）。
//
// 无映射的状态（客户端表无条目）：宿敌/一夫当关/热血沸腾/太上法身/巫毒/
// 挑衅/昏睡/燃血/镜天，灵兽触发技新增 4 条（#63）：炎火之心（强火自 buff）、
// 重置（下一技失效）、魔将（禁物理）、迅捷（减速技主人加速面，发明状态名）——
// 按基线 _send_effect_states 口径跳过状态行
// （"STATUS_KEY.get(st)=None → 整条 continue"）——不发 50/51/续期行（玩家
// 看不到图标），服务端状态表照常登记生效。
// 未映射直接发中文键会被 composer 白名单拒掉整条施法流，故必须跳行而不是照发。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"sync"
)

// statusNameMap 中文名 → 英文 addon_id（Load 后只读）。
var (
	statusNamesMu sync.RWMutex
	StatusNames   map[string]string
	statusKeys    map[string]bool // 英文键集合（直通判定）
	statusOnce    sync.Once
	statusErr     error
)

// wireOverrides 产品裁决补充映射（2026-12-02 用户裁决：镜天应**冰封**己方目标）。
// 状态键保持服务端独立「镜天」——防与冰冻封印（冰封术 control「封印」→seal）
// 同键合并（AddState turns 覆盖/到期清除连坐）；wire 行映射到客户端 seal：
// 头顶显示冰封图标 + 剩余回合角标，到期 51 清除。键独立、行可见，两全。
var wireOverrides = map[string]string{
	"镜天": "seal",
	// 圣巫 132090：服务端状态键保持"无敌"（emitDamage 的免伤闸按此键判定），
	// wire 行映射到圣巫专属图标 shengwu_wudi（1320901）。全仓 "state":"无敌"
	// 仅 3 处（skills_data.json:12012/40445/40478）均属 132090，不误伤。
	"无敌": "shengwu_wudi",
	// 八景宫 161070 熄灭：服务端状态键保持「太上法身」（emitDamage 的转法力闸
	// 按此键判定），wire 行映射到客户端状态表已有的 ximie（熄灭）条目——
	// 该状态在 info_fight_status 里的权威名就是「熄灭」，直接查「太上法身」
	// 无条目会被整条跳过（玩家看不到变身图标）。按 §10.12 纪律：只换 wire，不动 state 键。
	"太上法身": "ximie",
}

// LoadStatusNames 从 embed 加载状态名映射（幂等；首次 StatusWireKey 调用也会
// 触发懒加载——测试桩无需显式装载）。
func LoadStatusNames() error {
	statusOnce.Do(func() {
		statusErr = LoadStatusNamesFromFS(assets.EmbedAll)
	})
	return statusErr
}

// LoadStatusNamesFromFS 从给定 FS 加载（测试可注入内存 FS）。
func LoadStatusNamesFromFS(fsys fs.FS) error {
	raw, err := fs.ReadFile(fsys, "embed/data/status_names.json")
	if err != nil {
		return fmt.Errorf("读 status_names.json: %w", err)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("解析 status_names.json: %w", err)
	}
	// 线键必须同时存在于客户端 fight_status 白名单：status_names.json 里
	// 可能收录了客户端 info_fight_status 没有的「纯服务端隐藏状态」（奇袭/
	// 炎火之心/重置/魔将/迅捷/傀儡_虚弱…）——这些若照发 50 行，composer
	// 会以「AddonID 不在 fight_status 表」整条拒绝施法流（真机 2026-12-16
	// 17:52 实证：灵兽隐身普攻破隐触发奇袭 → 整次攻击被丢弃、51 yinshen
	// 也没下发，客户端看着像没动作且隐身不解除）。过滤后这些状态只在内
	// 部状态表生效，状态行跳过（与无映射状态同口径）。
	rawFS, err := fs.ReadFile(fsys, "embed/data/fight_status.json")
	if err != nil {
		return fmt.Errorf("读 fight_status.json: %w", err)
	}
	var whitelist map[string]json.RawMessage
	if err := json.Unmarshal(rawFS, &whitelist); err != nil {
		return fmt.Errorf("解析 fight_status.json: %w", err)
	}
	visible := make(map[string]string, len(m))
	for name, wire := range m {
		if _, ok := whitelist[wire]; ok {
			visible[name] = wire
		}
	}
	statusNamesMu.Lock()
	StatusNames = visible
	statusKeys = make(map[string]bool, len(visible)*2)
	for _, v := range visible {
		statusKeys[v] = true
	}
	for _, v := range wireOverrides {
		statusKeys[v] = true
	}
	statusNamesMu.Unlock()
	return nil
}

// StatusWireKey 中文状态名 → 客户端 addon_id；无映射返回 ok=false（调用侧
// 跳过状态行，服务端状态照常）。
// 直通：传入键若本身就是客户端英文 addon_id（映射值集合成员），原样返回——
// 兼容测试夹具与旧路径里已用英文键登记的状态。
func StatusWireKey(name string) (string, bool) {
	LoadStatusNames() // 懒加载（幂等）
	statusNamesMu.RLock()
	defer statusNamesMu.RUnlock()
	if k, ok := wireOverrides[name]; ok {
		return k, true
	}
	if StatusNames == nil {
		return "", false
	}
	if statusKeys[name] {
		return name, true
	}
	k, ok := StatusNames[name]
	return k, ok
}
