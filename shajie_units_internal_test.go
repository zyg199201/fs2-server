package fs2server

import "testing"

// shajie_units_internal_test.go —— Task 1：单位攻/防/速/等级/多技能下沉到 FightEnemy。
//
// 说明（相对 brief Step 1 字面量的设置层微调，断言表达式逐字照抄未改）：
//   - Copies 字段在本仓库类型为 []*ShajieFlowCopy（指针切片），字面量相应写成
//     []*ShajieFlowCopy{{...}}；
//   - 编成桥在单位 HP 解析不出时返回 ok=false（不臆造数值），测试单位补 HP: 100；
//   - 内联构造的 flow 不会经过 LoadShajieFlowDataFromFS，byName 索引表为空，
//     同包测试直接播种 byName，使 Copy(name) 能解析到该副本。
func TestShajieUnitAttrsFlowIntoFightEnemy(t *testing.T) {
	flow := &ShajieFlowDataFile{Copies: []*ShajieFlowCopy{{
		Name: "T",
		Fights: []ShajieFlowFight{{
			Quest: "q1",
			Units: []ShajieFlowUnit{{
				Name: "刀斧手", Shape: 32009, Order: 7,
				HP:  100,
				Atk: 550, Def: 150, Speed: 160, Grade: 60,
				Skills: []string{"1110101", "1110102"},
			}},
		}},
	}}}
	flow.byName = map[string]*ShajieFlowCopy{"T": flow.Copies[0]}
	es, ok := BuildShajieFightEnemies(flow, "T", "q1", "普通")
	if !ok || len(es) != 1 {
		t.Fatalf("编成失败: ok=%v n=%d", ok, len(es))
	}
	e := es[0]
	if e.Attack != 550 || e.Defence != 150 || e.Grade != 60 || e.SpeedOverride != 160 {
		t.Fatalf("属性未下沉: %+v", e)
	}
	if len(e.Skills) != 2 {
		t.Fatalf("多技能未下沉: %d", len(e.Skills))
	}
}

func TestShajieEnemySpeedOverrideWinsOverOrder(t *testing.T) {
	e := &FightEnemy{Order: 7, SpeedOverride: 160}
	if got := enemyAttrs(e)["iSpeed"]; got != 160 {
		t.Fatalf("iSpeed=%d 应为 160", got)
	}
	e2 := &FightEnemy{Order: 7} // 零值 = 旧口径
	if got := enemyAttrs(e2)["iSpeed"]; got != 7 {
		t.Fatalf("零值应回退 Order，实得 %d", got)
	}
}

// TestShajiePhaseSpawnCarriesAttrs 阶段增援必须带全属性：此前 phases[].spawn 只映射
// HP/Order，敖丙 70% 补进来的 4 个单位是白板（打不动人、一碰也不掉血）。
func TestShajiePhaseSpawnCarriesAttrs(t *testing.T) {
	flow := &ShajieFlowDataFile{Copies: []*ShajieFlowCopy{{
		Name: "T",
		Fights: []ShajieFlowFight{{
			Quest: "q1",
			Units: []ShajieFlowUnit{{
				Name: "主怪", Shape: 32045, Order: 13, Boss: true,
				HP: 90000, Atk: 3200, Def: 6000,
			}},
			Phases: []ShajieFlowPhase{{
				HPRatio: 0.7,
				Bubble:  "龙鳞已开！刀来——三将出阵！",
				Spawn: []ShajieFlowUnit{{
					Name: "青龙", Shape: 32013, Order: 22, HP: 9000,
					Atk: 2000, Def: 3000, Speed: 130, Grade: 70,
					Skills: []string{"1110104"},
					Bubble: "奉三太子令，取尔等首级！",
				}},
			}},
		}},
	}}}
	flow.byName = map[string]*ShajieFlowCopy{"T": flow.Copies[0]}

	win, phases := BuildShajieFightOptions(flow, "T", "q1", "普通")
	if win != "" {
		t.Fatalf("未配 win_mode 应为空，实得 %q", win)
	}
	if len(phases) != 1 || len(phases[0].Units) != 1 {
		t.Fatalf("阶段或增援数量错: %d / %v", len(phases), phases)
	}
	u := phases[0].Units[0]
	if u.Attack != 2000 || u.Defence != 3000 || u.SpeedOverride != 130 || u.Grade != 70 {
		t.Fatalf("阶段增援属性未下沉: Atk=%d Def=%d Spd=%d Grade=%d",
			u.Attack, u.Defence, u.SpeedOverride, u.Grade)
	}
	if len(u.Skills) != 1 {
		t.Fatalf("阶段增援技能未下沉: %d", len(u.Skills))
	}
	if phases[0].Bubble != "龙鳞已开！刀来——三将出阵！" || u.Bubble != "奉三太子令，取尔等首级！" {
		t.Fatalf("阶段/增援喊话未下沉: %q / %q", phases[0].Bubble, u.Bubble)
	}
}
