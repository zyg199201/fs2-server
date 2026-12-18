package fs2server

import (
	shajiepkg "fs2server/internal/shajie"
	skillpkg "fs2server/internal/skill"
	"testing"
	"testing/fstest"
)

// shajie_flow_data_internal_test.go —— 阶段流程数据守卫。
// 阶段配置里的副本名 / 任务 id 必须与客户端权威表对齐，实体 id 段不得与真实 NPC
// 及临时离开入口冲突，坐标必须在场景格坐标范围内。

func TestShajieFlowData_Guard(t *testing.T) {
	flow, err := LoadShajieFlowData()
	if err != nil {
		t.Fatalf("加载阶段流程: %v", err)
	}
	quests, err := shajiepkg.LoadShajieQuestData()
	if err != nil {
		t.Fatalf("加载任务链: %v", err)
	}
	data, err := LoadShajieData()
	if err != nil {
		t.Fatalf("加载副本主表: %v", err)
	}
	if len(flow.Copies) == 0 {
		t.Fatal("阶段流程没有任何副本")
	}
	for _, c := range flow.Copies {
		cp := data.CopyByName(c.Name)
		if cp == nil {
			t.Fatalf("阶段流程副本 %q 在权威主表里不存在", c.Name)
		}
		chain := quests.Quests(c.Name)
		if len(chain) == 0 {
			t.Fatalf("副本 %q 没有权威任务链", c.Name)
		}
		for _, n := range c.Nodes {
			if quests.Index(c.Name, n.Quest) < 0 {
				t.Fatalf("副本 %q 的节点任务 %q 不在权威任务链里", c.Name, n.Quest)
			}
			if n.Kind == ShajieNodeBoss {
				ok := false
				for _, p := range cp.Process {
					if p.Quest == n.Quest {
						ok = true
						break
					}
				}
				if !ok {
					t.Fatalf("boss 节点 %q 不对应主表任何 Process[].Quest", n.Quest)
				}
			}
			scene := int32(0)
			if len(cp.InitPos) >= 3 {
				scene = cp.InitPos[0]
			}
			for i, e := range n.Entities {
				if e.X < 0 || e.X > 999 || e.Y < 0 || e.Y > 999 {
					t.Fatalf("任务 %q 实体 %q 坐标越界 (%d,%d)", n.Quest, e.Key, e.X, e.Y)
				}
				id := ShajieStageEntityID(scene, i)
				if id == ShajieTempExitNPCID(scene) {
					t.Fatalf("任务 %q 实体 %q 的 id 与临时离开入口冲突", n.Quest, e.Key)
				}
				for idx := range NPCsInScene(scene) {
					if NPCEntityID(scene, idx) == id {
						t.Fatalf("任务 %q 实体 %q 的 id 与真实 NPC 冲突", n.Quest, e.Key)
					}
				}
			}
			// 巡逻刍狗与工匠的 id 段同样不得与真实 NPC、临时离开入口、节点实体冲突。
			for i, p := range n.Patrols {
				ids := map[string]int32{
					"巡逻实体": ShajieStagePatrolEntityID(scene, i),
				}
				if p.Repairer != nil {
					ids["工匠"] = ShajieStageRepairerEntityID(scene, i)
				}
				for label, id := range ids {
					if id == ShajieTempExitNPCID(scene) {
						t.Fatalf("任务 %q %s %q 的 id 与临时离开入口冲突", n.Quest, label, p.Key)
					}
					for j := range n.Entities {
						if ShajieStageEntityID(scene, j) == id {
							t.Fatalf("任务 %q %s %q 的 id 与节点实体冲突", n.Quest, label, p.Key)
						}
					}
					for idx := range NPCsInScene(scene) {
						if NPCEntityID(scene, idx) == id {
							t.Fatalf("任务 %q %s %q 的 id 与真实 NPC 冲突", n.Quest, label, p.Key)
						}
					}
				}
			}
		}
	}
}

// TestShajieFlowData_DonghaiFightGuard 东海七场战斗的编成守卫：站位、技能 id、
// BOSS 位置、提示文本。只查东海——其它副本存量的历史编成不在本任务范围。
func TestShajieFlowData_DonghaiFightGuard(t *testing.T) {
	flow, err := LoadShajieFlowData()
	if err != nil {
		t.Fatalf("加载阶段流程: %v", err)
	}
	skills, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载技能表: %v", err)
	}
	cp := flow.Copy("东海")
	if cp == nil {
		t.Fatal("阶段流程里没有东海")
	}
	diffs := []string{"普通", "困难", "神话"}
	for _, f := range cp.Fights {
		for _, diff := range diffs {
			orders := map[int32]string{}
			hasBoss := false
			for _, u := range f.Units {
				if !ShajieUnitAllowed(u, diff) {
					continue
				}
				if prev, dup := orders[u.Order]; dup {
					t.Fatalf("%s 难度 %s order=%d 重复：%q 与 %q", f.Quest, diff, u.Order, prev, u.Name)
				}
				orders[u.Order] = u.Name
				if u.Boss && u.Order == 13 {
					hasBoss = true
				}
				ids := append([]string{}, u.Skills...)
				if u.Skill != "" {
					ids = append(ids, u.Skill)
				}
				for _, sid := range ids {
					if skills.ByID[sid] == nil {
						t.Fatalf("%s 难度 %s 单位 %q 的技能 %q 在 skills_data 里不存在", f.Quest, diff, u.Name, sid)
					}
				}
			}
			// 只有「主怪死即胜」的场次才要求 BOSS 占 13 位；小战斗是全灭即胜，
			// 场上只有普通敌人，不设主怪。
			if f.WinMode == "boss" && !hasBoss {
				t.Fatalf("%s 难度 %s 是 win_mode=boss 但没有 BOSS 占 13 位", f.Quest, diff)
			}
		}
	}
}

func TestShajieFlowData_InvalidRejected(t *testing.T) {
	bad := []string{
		`{"copies":[{"name":"x","nodes":[{"quest":"q","kind":"unknown"}]}]}`,
		`{"copies":[{"name":"x","nodes":[{"quest":"q","kind":"interact_all"}]}]}`,
		`{"copies":[{"name":"x","nodes":[{"quest":"q","kind":"reach"}]}]}`,
		`{"copies":[{"name":"x","nodes":[{"quest":"q","kind":"interact_all","entities":[{"key":"a","name":"A","action":"jump"}]}]}]}`,
		// drive 实体缺乔装：玩家永远赶不走官兵，必须在启动期拦下。
		`{"copies":[{"name":"x","nodes":[{"quest":"q","kind":"interact_all","entities":[{"key":"a","name":"A","x":1,"y":1,"action":"drive"}]}]}]}`,
		// drive 实体缺监斩区。
		`{"copies":[{"name":"x","nodes":[{"quest":"q","kind":"interact_all","disguise":{"icon":1},"entities":[{"key":"a","name":"A","x":1,"y":1,"action":"drive"}]}]}]}`,
		// drive 实体在监斩区外。
		`{"copies":[{"name":"x","nodes":[{"quest":"q","kind":"interact_all","disguise":{"icon":1},"zone":{"name":"z","x":50,"y":50,"radius":5},"entities":[{"key":"a","name":"A","x":1,"y":1,"action":"drive"}]}]}]}`,
		// 巡逻实体只有一个路径点。
		`{"copies":[{"name":"x","nodes":[{"quest":"q","kind":"interact_all","entities":[{"key":"a","name":"A","action":"talk"}],"patrols":[{"key":"d","name":"D","icon":1,"vision":8,"speed":2,"path":[{"x":1,"y":1}]}]}]}]}`,
		// 巡逻实体缺视野/速度。
		`{"copies":[{"name":"x","nodes":[{"quest":"q","kind":"interact_all","entities":[{"key":"a","name":"A","action":"talk"}],"patrols":[{"key":"d","name":"D","icon":1,"path":[{"x":1,"y":1},{"x":2,"y":2}]}]}]}]}`,
		// 工匠缺修复时长。
		`{"copies":[{"name":"x","nodes":[{"quest":"q","kind":"interact_all","entities":[{"key":"a","name":"A","action":"talk"}],"patrols":[{"key":"d","name":"D","icon":1,"vision":8,"speed":2,"path":[{"x":1,"y":1},{"x":2,"y":2}],"repairer":{"key":"r","name":"R","icon":2,"x":1,"y":1}}]}]}]}`,
	}
	for i, raw := range bad {
		fsys := fstest.MapFS{"embed/data/shajie_flow_data.json": &fstest.MapFile{Data: []byte(raw)}}
		if _, err := LoadShajieFlowDataFromFS(fsys); err == nil {
			t.Fatalf("脏配置 #%d 应被拒绝", i)
		}
	}
}
