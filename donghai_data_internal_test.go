package fs2server

import (
	"strings"
	"testing"
)

// donghai_data_internal_test.go —— 东海 7 场战斗的数据落地守卫。
//
// 与 `TestShajieFlowData_DonghaiFightGuard` 互补：那个测的是「数据自身合法」
// （order/hp/技能 id），这里测的是**数据经编成桥之后真的是设计那套东西**：
// 血量没动、三围按难度分档、器魂不出手且数量按难度、阶段增援真能算出 HP、
// 形象 id 与设计 §7 对得上、喊话与面板模板都配了。

func loadDonghai(t *testing.T) (*ShajieFlowDataFile, *ShajieFlowCopy) {
	t.Helper()
	flow, err := LoadShajieFlowData()
	if err != nil {
		t.Fatalf("加载阶段流程: %v", err)
	}
	cp := flow.Copy("东海")
	if cp == nil {
		t.Fatal("阶段流程里没有东海")
	}
	return flow, cp
}

// TestDonghaiHPUntouched 三条硬约束之一：血量一律不动。
func TestDonghaiHPUntouched(t *testing.T) {
	flow, _ := loadDonghai(t)
	cases := []struct {
		quest  string
		name   string
		hpWant map[string]int32
	}{
		{"sj_dhM002", "李艮", map[string]int32{"普通": 20000, "困难": 40000, "神话": 60000}},
		{"sj_dhM006", "章鱼头领", map[string]int32{"普通": 20000, "困难": 40000, "神话": 60000}},
		{"sj_dhM007", "敖丙", map[string]int32{"普通": 30000, "困难": 60000, "神话": 90000}},
	}
	for _, c := range cases {
		for diff, want := range c.hpWant {
			es, ok := BuildShajieFightEnemies(flow, "东海", c.quest, diff)
			if !ok {
				t.Fatalf("%s/%s 编成失败", c.quest, diff)
			}
			var got int32
			for _, e := range es {
				if e.Name == c.name {
					got = e.MaxHP
				}
			}
			if got != want {
				t.Fatalf("%s %s 血量=%d want %d（血量一律不动）", c.name, diff, got, want)
			}
		}
	}
}

// TestDonghaiAttrsByDifficulty 三围按难度递增，不从单值平移。
func TestDonghaiAttrsByDifficulty(t *testing.T) {
	flow, _ := loadDonghai(t)
	want := map[string][3]int32{
		"普通": {1800, 3000, 105},
		"困难": {2200, 4000, 115},
		"神话": {2600, 5000, 125},
	}
	for diff, w := range want {
		es, ok := BuildShajieFightEnemies(flow, "东海", "sj_dhM002", diff)
		if !ok {
			t.Fatalf("%s 编成失败", diff)
		}
		var boss *FightEnemy
		for _, e := range es {
			if e.IsBoss {
				boss = e
			}
		}
		if boss == nil {
			t.Fatalf("%s 没有 BOSS", diff)
		}
		if boss.Attack != w[0] || boss.Defence != w[1] || boss.SpeedOverride != w[2] {
			t.Fatalf("%s 李艮 攻/防/速=%d/%d/%d want %v",
				diff, boss.Attack, boss.Defence, boss.SpeedOverride, w)
		}
	}
}

// TestDonghaiSupportOnlyCount 器魂只挂增益不出手，数量按难度（普通 2 / 困难 4 / 神话 3）。
func TestDonghaiSupportOnlyCount(t *testing.T) {
	flow, _ := loadDonghai(t)
	want := map[string]int{"普通": 2, "困难": 4, "神话": 3}
	for diff, w := range want {
		es, ok := BuildShajieFightEnemies(flow, "东海", "sj_dhM007", diff)
		if !ok {
			t.Fatalf("%s 编成失败", diff)
		}
		n := 0
		for _, e := range es {
			if e.SupportOnly {
				n++
			}
		}
		if n != w {
			t.Fatalf("%s 器魂数=%d want %d", diff, n, w)
		}
	}
}

// TestDonghaiPhaseSpawnResolvable 阶段增援必须能算出 HP（hp_ratio_of_boss 在
// phases 里算不出来会让整阶段被静默跳过），且数量按难度（普通无小龙）。
func TestDonghaiPhaseSpawnResolvable(t *testing.T) {
	flow, _ := loadDonghai(t)
	want := map[string]int{"普通": 1, "困难": 4, "神话": 4}
	for diff, w := range want {
		_, phases := BuildShajieFightOptions(flow, "东海", "sj_dhM007", diff)
		if len(phases) != 2 {
			t.Fatalf("%s 阶段数=%d want 2", diff, len(phases))
		}
		if got := len(phases[0].Units); got != w {
			t.Fatalf("%s 阶段2 增援数=%d want %d", diff, got, w)
		}
		for _, u := range phases[0].Units {
			if u.HP <= 0 || u.MaxHP != u.HP {
				t.Fatalf("%s 增援 %q 血量未落: %d/%d", diff, u.Name, u.HP, u.MaxHP)
			}
			if u.Name != "敖丙之刃" && u.Attack <= 0 {
				t.Fatalf("%s 增援 %q 攻击为 0（白板）", diff, u.Name)
			}
		}
		// 阶段 2 的喊话与技能组必须都配了，否则阶段切换只剩外形变化。
		if phases[0].Bubble == "" || len(phases[0].Skills) == 0 {
			t.Fatalf("%s 阶段2 缺 bubble/skills", diff)
		}
		if phases[1].Bubble == "" || len(phases[1].Skills) == 0 {
			t.Fatalf("%s 阶段3 缺 bubble/skills", diff)
		}
		if phases[1].AllyDamage != 3000 {
			t.Fatalf("%s 阶段3 哪吒助战=%d want 3000", diff, phases[1].AllyDamage)
		}
	}
}

// TestDonghaiShapesMatchDesign 形象按设计 §7 逐条对齐（4 处错配必须修掉）。
func TestDonghaiShapesMatchDesign(t *testing.T) {
	flow, _ := loadDonghai(t)
	wantShape := map[string]int32{
		"李艮": 32045, "章鱼头领": 32046, "敖丙": 32064,
		"海之魂": 23006, "海之魄": 32051, "墨灵": 23003, "血书生": 24004,
		"守壳蚌精": 32047, "龙女侍卫": 31044, "口水怪": 32052,
		"邪魂": 25001, "石傀": 32044, "龙尾龟": 21007,
		"赤琉金甲": 32054, "金甲": 32054, "水灵珠": 23004, "水灵": 23004,
		"龙脊盾": 25006, "金锤": 32050, "风灵": 23008, "诡镜": 23005,
		"护身器魂": 23002, "聚灵器魂": 25009, "潮汐侍从": 32010,
	}
	// 逐场逐难度扫描主编成与阶段增援里的单位名 → shape。
	for _, quest := range []string{"sj_dhM0012", "sj_dhM002", "sj_dhM004_guard", "sj_dhM0041", "sj_dhM0042", "sj_dhM006", "sj_dhM007"} {
		for _, diff := range []string{"普通", "困难", "神话"} {
			if es, ok := BuildShajieFightEnemies(flow, "东海", quest, diff); ok {
				for _, e := range es {
					if w, hit := wantShape[e.Name]; hit && e.Shape != w {
						t.Fatalf("%s/%s %s shape=%d want %d", quest, diff, e.Name, e.Shape, w)
					}
				}
			}
			_, phases := BuildShajieFightOptions(flow, "东海", quest, diff)
			for _, ph := range phases {
				for _, e := range ph.Units {
					if w, hit := wantShape[e.Name]; hit && e.Shape != w {
						t.Fatalf("%s/%s 增援 %s shape=%d want %d", quest, diff, e.Name, e.Shape, w)
					}
					if e.Name == "青龙" || e.Name == "绿龙" || e.Name == "白龙" {
						if e.Shape != 32013 {
							t.Fatalf("小龙 %s shape=%d want 32013（客户端唯一龙形）", e.Name, e.Shape)
						}
					}
				}
			}
		}
	}
}

// TestDonghaiBubblesAndPanels 三场 BOSS 战必须都配了开场喊话与面板模板；
// 面板模板里的占位符必须是引擎认识的（{p} / {k}），不认识的占位符会被原样
// 打到玩家界面上。
func TestDonghaiBubblesAndPanels(t *testing.T) {
	flow, _ := loadDonghai(t)
	for _, q := range []string{"sj_dhM002", "sj_dhM006", "sj_dhM007"} {
		f, ok := flow.Fight("东海", q)
		if !ok {
			t.Fatalf("%s 无编成", q)
		}
		if f.PanelDesc == "" {
			t.Fatalf("%s 缺 panel_desc", q)
		}
		if !strings.Contains(f.PanelDesc, "{p}") {
			t.Fatalf("%s panel_desc 缺 {p}: %q", q, f.PanelDesc)
		}
		// 只允许 {p}/{k}，其他花括号一律视为写错。
		rest := strings.NewReplacer("{p}", "", "{k}", "").Replace(f.PanelDesc)
		if strings.ContainsAny(rest, "{}") {
			t.Fatalf("%s panel_desc 有未识别占位符: %q", q, f.PanelDesc)
		}
		if len([]rune(f.PanelDesc)) > 30 {
			t.Fatalf("%s panel_desc 过长（客户端单行）: %d 字", q, len([]rune(f.PanelDesc)))
		}
		bossBubble := false
		for _, u := range f.Units {
			if u.Boss && u.Bubble != "" {
				bossBubble = true
			}
		}
		if !bossBubble {
			t.Fatalf("%s 的 BOSS 没配开场喊话", q)
		}
	}
	// 敖丙三具器魂被拆的那句、李艮断翼那句都要有人喊。
	ao, _ := flow.Fight("东海", "sj_dhM007")
	li, _ := flow.Fight("东海", "sj_dhM002")
	if ao.Units[0].RallyBubble == "" || li.Units[0].RallyBubble == "" {
		t.Fatal("BOSS 缺 rally_bubble（同伴阵亡喊话）")
	}
}
