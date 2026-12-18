package fs2server

import (
	skillpkg "fs2server/internal/skill"
	summonpkg "fs2server/internal/summon"
	"testing"
)

// TestSummonSkillSetRandomRespectsCap 验证开宠点亮规则（用户口径 2026-12-13 修正版）：
//   - 点亮范围 = 解锁境界 ≤ cap（灵兽自身境界）的技能，更高境界一律不点亮；
//   - 分区上限：公共 ≤3、专精 ≤3（这是上限，不是配额）；
//   - 点亮总数 = 1..两区容量之和 之间的随机值，不是恒定满配；
//   - 点亮 ≠ 装孔：技能孔/专精栏由这里返回空，装孔见 SummonSkillActivateOnOpen。
func TestSummonSkillSetRandomRespectsCap(t *testing.T) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("技能配置未加载: %v", summonSkillErr)
	}
	const typeID = 11011
	for cap := uint32(1); cap <= 5; cap++ {
		_, allLib, _, _ := summonSkillCollect(typeID, cap)
		racePool, commonPool := summonSkillSplitRacePool(cfg, typeID, cap, allLib)
		zoneCap := func(n int) int {
			if n > 3 {
				return 3
			}
			return n
		}
		maxTotal := zoneCap(len(racePool)) + zoneCap(len(commonPool))
		if maxTotal > len(allLib) {
			maxTotal = len(allLib)
		}
		if maxTotal < 1 {
			t.Fatalf("cap=%d 可点亮池为空，无法验证", cap)
		}
		raceSet := map[string]bool{}
		for _, b := range racePool {
			raceSet[b] = true
		}
		groups := map[uint32]int{}
		for _, base := range allLib {
			groups[cfg.baseJingjie[base]]++
		}
		seens := map[int]bool{}
		rounds := 120
		for i := 0; i < rounds; i++ {
			skills, lib, talents := SummonSkillSetRandom(typeID, cap)
			if len(skills) != 0 {
				t.Fatalf("cap=%d 点亮函数不应填技能孔，实得 %d 个", cap, len(skills))
			}
			if len(talents) != 0 {
				t.Fatalf("cap=%d 专精栏应初始为空，实得 %d 个", cap, len(talents))
			}
			if len(lib) < 1 || len(lib) > maxTotal {
				t.Fatalf("cap=%d 点亮 %d 个，应在 1..%d 之间（专精池 %d / 公共池 %d）",
					cap, len(lib), maxTotal, len(racePool), len(commonPool))
			}
			seens[len(lib)] = true
			zones := map[bool]int{}
			litByJj := map[uint32]int{}
			for _, base := range lib {
				jj, ok := cfg.baseJingjie[base]
				if !ok {
					t.Fatalf("cap=%d 点亮技能 %q 不在配置索引", cap, base)
				}
				// 种族天生技（policy.include_bases 点名）固定 jingjie=0，属于必得项，
				// 不受「不超过灵兽自身境界」的约束。
				if cfg.zeroAllow[base] {
					litByJj[jj]++
					zones[raceSet[base]]++
					continue
				}
				if jj == 0 || jj > cap {
					t.Fatalf("cap=%d 点亮了境界 %d 的技能 %q（超过灵兽自身境界）", cap, jj, base)
				}
				litByJj[jj]++
				zones[raceSet[base]]++
			}
			if zones[true] > 3 {
				t.Fatalf("cap=%d 专精技能点亮 %d 个，超过 3 格上限：%v", cap, zones[true], lib)
			}
			if zones[false] > 3 {
				t.Fatalf("cap=%d 公共技能点亮 %d 个，超过 3 格上限：%v", cap, zones[false], lib)
			}
			// 境界覆盖是「名额够才有」的软约束：点亮总数小时优先保证两区都有，
			// 不再强制每个境界各 1 个（面板空白页可以用元宝补激活）。
			_ = groups
		}
		if len(seens) < 2 {
			t.Fatalf("cap=%d 连续 %d 轮点亮数量恒为 %v，缺少随机性", cap, rounds, seens)
		}
	}
}

// TestSummonSkillSetRandomLightsOnly 保证开出的灵兽上方有点亮技能、技能孔为空。
func TestSummonSkillSetRandomLightsOnly(t *testing.T) {
	for _, cap := range []uint32{1, 3, 5} {
		skills, lib, _ := SummonSkillSetRandom(11011, cap)
		if len(lib) == 0 {
			t.Fatalf("cap=%d 开出的灵兽没有任何点亮技能", cap)
		}
		if len(skills) != 0 {
			t.Fatalf("cap=%d 点亮函数不应预装技能孔", cap)
		}
	}
}

// TestSummonSkillActivateOnOpenFillsUnlockedSlots 验证「开出来即可用」：
// 已激活栏按**已解锁孔位**填——普通 1 个、稀有 2 个、珍品及以上 3 个
// （1 级灵兽：孔 1 看境界、孔 2 看品质≥2、孔 3 要境界 2、孔 4 看品质≥3）。
func TestSummonSkillActivateOnOpenFillsUnlockedSlots(t *testing.T) {
	data, _ := skillpkg.LoadSkillData()
	isPassive := func(base string) bool {
		full, ok := SummonSkillFullIDAt(base, 1)
		if !ok {
			return true
		}
		if data != nil {
			if s, _ := summonSkillDataLookup(data, full); s != nil && s.Passive {
				return true
			}
		}
		return false
	}
	// 挑 6 个「境界 ≤3 的主动技能」作为点亮列表。
	var bases []string
	for _, b := range SummonSkillBasesForTest() {
		jj, ok := SummonSkillJingjie(b)
		if !ok || jj < 1 || jj > 3 || isPassive(b) {
			continue
		}
		bases = append(bases, b)
		if len(bases) == 6 {
			break
		}
	}
	if len(bases) < 3 {
		t.Fatalf("可用主动 base 不足 3 个：%v", bases)
	}

	wantByGrow := map[uint32]int{1: 1, 2: 2, 3: 3, 4: 3}
	for grow, want := range wantByGrow {
		got := SummonSkillActivateOnOpen(bases, grow, 1)
		n := 0
		for _, v := range got {
			if v != "" {
				n++
			}
		}
		if n != want {
			t.Fatalf("grow=%d 已激活 %d 个，期望 %d（已解锁孔位数）", grow, n, want)
		}
		tmp := &SummonInstance{Grow: grow, Jingjie: 1}
		for i, v := range got {
			if v == "" {
				continue
			}
			if !SummonSkillSlotUnlocked(tmp, i+1) {
				t.Fatalf("grow=%d 技能 %q 落在未解锁孔位 %d", grow, v, i+1)
			}
			if _, ok := SummonSkillFullIDAt(baseOfSkillID(v), 1); !ok {
				t.Fatalf("grow=%d 激活的技能 %q 不是合法完整 id", grow, v)
			}
		}
	}
}

// TestSummonSkillActivateOnOpenSkipsPassive 纯被动技能不占技能孔位。
func TestSummonSkillActivateOnOpenSkipsPassive(t *testing.T) {
	data, _ := skillpkg.LoadSkillData()
	if data == nil {
		t.Skip("技能表未加载")
	}
	var passive, active string
	for _, b := range SummonSkillBasesForTest() {
		if jj, ok := SummonSkillJingjie(b); !ok || jj != 1 {
			continue
		}
		full, ok := SummonSkillFullIDAt(b, 1)
		if !ok {
			continue
		}
		s, _ := summonSkillDataLookup(data, full)
		if s == nil {
			continue
		}
		if s.Passive && passive == "" {
			passive = b
		}
		if !s.Passive && active == "" {
			active = b
		}
		if passive != "" && active != "" {
			break
		}
	}
	if passive == "" || active == "" {
		t.Skip("配置里缺同境界的主动/被动技能，跳过")
	}
	got := SummonSkillActivateOnOpen([]string{passive, active}, 3, 1)
	if len(got) == 0 || got[0] == "" {
		t.Fatalf("应把主动技能装进孔 1，实得 %v", got)
	}
	if baseOfSkillID(got[0]) != active {
		t.Fatalf("孔 1 应是主动技能 %q，实得 %q", active, got[0])
	}
}

// TestSummonSkillSetRandomCoversCommonAndRace 点亮要同时覆盖「公共技能」与
// 「专精技能（种族）」：客户端把 SkillLib 按 data.race_skill_list[race] 分两区展示，
// 只随机大池容易让专精区全空（用户 2026-12-13 反馈）。
func TestSummonSkillSetRandomCoversCommonAndRace(t *testing.T) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("技能配置未加载: %v", summonSkillErr)
	}
	// 找一只有种族技能的灵兽做样本（通用族没有专精技能）。
	typeID := uint32(0)
	for _, id := range summonpkg.SummonTypeIDs("", 0, 0) {
		prop := summonpkg.SummonProp(id)
		cls := summonRaceClass[prop.Race]
		if cfg.RaceClass != nil {
			if v, ok := cfg.RaceClass[prop.Race]; ok {
				cls = v
			}
		}
		if cls == 0 {
			continue
		}
		for j := uint32(1); j <= prop.Jingjie; j++ {
			if len(cfg.race[cls][j]) > 0 {
				typeID = id
				break
			}
		}
		if typeID != 0 {
			break
		}
	}
	if typeID == 0 {
		t.Skip("配置里找不到带种族技能的灵兽")
	}
	prop := summonpkg.SummonProp(typeID)
	cls := summonRaceClass[prop.Race]
	if cfg.RaceClass != nil {
		if v, ok := cfg.RaceClass[prop.Race]; ok {
			cls = v
		}
	}
	raceSet := map[string]bool{}
	// j=0 桶里只有 policy.include_bases 点名的种族天生技，与生产代码同口径算「专精」。
	for j := uint32(0); j <= prop.Jingjie; j++ {
		for _, b := range cfg.race[cls][j] {
			raceSet[b] = true
		}
	}
	// 多跑几轮，确认随机不会把某一类漏掉。
	// 注：点亮总数现在是 1..6 随机，唯一名额可能只落在一区，所以「两类都覆盖」
	// 只对 ≥2 个的情况断言；1 个的情况允许单区。某一区池子为空时不做该断言。
	_, allLib, _, _ := summonSkillCollect(typeID, prop.Jingjie)
	racePool, commonPool := summonSkillSplitRacePool(cfg, typeID, prop.Jingjie, allLib)
	bothZonesAvailable := len(racePool) > 0 && len(commonPool) > 0
	for i := 0; i < 40; i++ {
		_, lib, _ := SummonSkillSetRandom(typeID, prop.Jingjie)
		hasRace, hasCommon := false, false
		for _, b := range lib {
			if raceSet[b] {
				hasRace = true
			} else {
				hasCommon = true
			}
		}
		if bothZonesAvailable && len(lib) >= 2 && (!hasRace || !hasCommon) {
			t.Fatalf("第 %d 轮点亮 %d 个却漏了一类（专精=%v 公共=%v）：typeid=%d %v",
				i, len(lib), hasRace, hasCommon, typeID, lib)
		}
	}
}

// TestTrimSummonSkillLibToJingjie 老存档迁移：点亮技能不得超过灵兽的**携带境界**
// （= 图鉴境界），已激活栏里因此失效的栏位要被清掉；迁移幂等。
//
// 样本必须挑图鉴境界 = 1 的灵兽：否则 4 境技能在 max(当前境界, 图鉴境界) 口径下
// 是合法的，裁不掉（那属于另一个用例 TestTrimUsesCarryJingjie 的覆盖范围）。
func TestTrimSummonSkillLibToJingjie(t *testing.T) {
	var low, high string
	for _, b := range SummonSkillBasesForTest() {
		jj, ok := SummonSkillJingjie(b)
		if !ok {
			continue
		}
		if jj == 1 && low == "" {
			low = b
		}
		if jj == 4 && high == "" {
			high = b
		}
	}
	if low == "" || high == "" {
		t.Skipf("配置里缺境界 1/4 的技能：low=%q high=%q", low, high)
	}
	highFull, ok := SummonSkillFullIDAt(high, 4)
	if !ok {
		t.Fatalf("境界 4 技能 %q 取不到完整 id", high)
	}
	typeID := summonTestTypeWithCarry(t, 1)
	if typeID == 0 {
		t.Skip("配置里找不到图鉴境界 1 的灵兽")
	}

	s := &SummonInstance{TypeID: typeID, Grade: 1, Jingjie: 1, Grow: 1}
	s.SkillLib = []string{low, high}
	s.Skills = []string{highFull}

	if !trimSummonSkillLibToJingjie(s) {
		t.Fatal("应裁掉高于灵兽境界的点亮技能")
	}
	if len(s.SkillLib) != 1 || s.SkillLib[0] != low {
		t.Fatalf("裁剪后点亮应为 [%q]，实得 %v", low, s.SkillLib)
	}
	for _, v := range s.Skills {
		if v == "" {
			continue
		}
		if baseOfSkillID(v) != low {
			t.Fatalf("已激活栏残留超境界技能 %q", v)
		}
	}
	if trimSummonSkillLibToJingjie(s) {
		t.Fatal("裁剪应幂等，第二次不应再改动")
	}
}

// summonTestTypeWithCarry 找一只图鉴境界（= 携带境界）等于 want 的灵兽类型。
func summonTestTypeWithCarry(t *testing.T, want uint32) uint32 {
	t.Helper()
	for _, id := range summonpkg.SummonTypeIDs("", 0, 0) {
		if summonpkg.SummonProp(id).Jingjie == want {
			return id
		}
	}
	return 0
}

// TestSummonSkillSetRandomZoneCaps 客户端兽笼预览「公共技能」「专精技能」各只有
// 3 格（用户 2026-12-13 口径：9 格满配），点亮必须分区限量 —— 否则随机到 4 个
// 公共技能时预览只画 3 个，开笼后凭空多出一个，预览与实物对不上。
func TestSummonSkillSetRandomZoneCaps(t *testing.T) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("技能配置未加载: %v", summonSkillErr)
	}
	typeID := uint32(0)
	for _, id := range summonpkg.SummonTypeIDs("", 0, 0) {
		prop := summonpkg.SummonProp(id)
		if prop.Jingjie < 3 {
			continue
		}
		cls := summonRaceClass[prop.Race]
		if cfg.RaceClass != nil {
			if v, ok := cfg.RaceClass[prop.Race]; ok {
				cls = v
			}
		}
		if cls == 0 || len(cfg.race[cls][1]) == 0 {
			continue
		}
		typeID = id
		break
	}
	if typeID == 0 {
		t.Skip("配置里找不到带种族技能的高境界灵兽")
	}
	capJ := summonpkg.SummonProp(typeID).Jingjie
	_, litPool, _, _ := summonSkillCollect(typeID, capJ)
	racePool, _ := summonSkillSplitRacePool(cfg, typeID, capJ, litPool)
	raceSet := map[string]bool{}
	for _, b := range racePool {
		raceSet[b] = true
	}
	for i := 0; i < 60; i++ {
		_, lib, _ := SummonSkillSetRandom(typeID, capJ)
		race, common := 0, 0
		for _, b := range lib {
			if raceSet[b] {
				race++
			} else {
				common++
			}
		}
		if race > 3 {
			t.Fatalf("第 %d 轮专精点亮 %d 个，超过预览 3 格：%v", i, race, lib)
		}
		if common > 3 {
			t.Fatalf("第 %d 轮公共点亮 %d 个，超过预览 3 格：%v", i, common, lib)
		}
		if len(lib) > 6 {
			t.Fatalf("第 %d 轮点亮 %d 个，超过 9 格满配的 3+3：%v", i, len(lib), lib)
		}
	}
}

// TestTrimUsesCarryJingjie 兽笼开出的灵兽恒定 1 级，点亮上限却是预览上显示的
// 携带境界（图鉴境界）：1 级宠点亮到 4 境必须在重登后被保留，只有超过图鉴境界的
// 5 境才算脏数据。旧实现按「当前境界」裁，会把开笼掷出的高境界技能整批删掉。
func TestTrimUsesCarryJingjie(t *testing.T) {
	var jj4, jj5 string
	for _, b := range SummonSkillBasesForTest() {
		jj, ok := SummonSkillJingjie(b)
		if !ok {
			continue
		}
		if jj == 4 && jj4 == "" {
			jj4 = b
		}
		if jj == 5 && jj5 == "" {
			jj5 = b
		}
	}
	if jj4 == "" {
		t.Skip("配置里缺境界 4 的技能")
	}
	typeID := summonTestTypeWithCarry(t, 4)
	if typeID == 0 {
		t.Skip("配置里找不到图鉴境界 4 的灵兽")
	}

	s := &SummonInstance{TypeID: typeID, Grade: 1, Jingjie: 1, Grow: 1, SkillLib: []string{jj4}}
	trimSummonSkillLibToJingjie(s)
	if len(s.SkillLib) != 1 || s.SkillLib[0] != jj4 {
		t.Fatalf("图鉴开到 4 境的 1 级灵兽，4 境点亮必须保留，实得 %v", s.SkillLib)
	}

	if jj5 == "" {
		return
	}
	s2 := &SummonInstance{TypeID: typeID, Grade: 1, Jingjie: 1, Grow: 1, SkillLib: []string{jj4, jj5}}
	trimSummonSkillLibToJingjie(s2)
	for _, b := range s2.SkillLib {
		if b == jj5 {
			t.Fatalf("超出携带境界（4）的 5 境技能应被裁掉，实得 %v", s2.SkillLib)
		}
	}
	if len(s2.SkillLib) != 1 || s2.SkillLib[0] != jj4 {
		t.Fatalf("裁剪后应只剩 4 境点亮，实得 %v", s2.SkillLib)
	}
}
