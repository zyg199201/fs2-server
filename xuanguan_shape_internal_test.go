package fs2server

// xuanguan_shape_internal_test.go —— 怪物外形必须与客户端角色名一致（不按数组下标乱配）。

import (
	dungeoncfg "fs2server/internal/dungeon"
	"testing"
)

func xuanGuanShapeSet() map[int32]bool {
	out := map[int32]bool{}
	for _, id := range LoadClientCharacterNames() {
		out[id] = true
	}
	return out
}

// 1. 客户端角色名表可解析：刍狗/夜叉等真实名字存在，旧配置的 10009 不存在。
func TestLoadClientCharacterNames(t *testing.T) {
	names := LoadClientCharacterNames()
	if names == nil {
		t.Fatal("客户端角色名表加载失败")
	}
	if id := names["刍狗"]; id != 25004 {
		t.Fatalf("刍狗外形应为 25004，实得 %d", id)
	}
	if id := names["夜叉"]; id != 32045 {
		t.Fatalf("夜叉外形应为 32045，实得 %d", id)
	}
	if _, ok := names["玄关弟子"]; ok {
		t.Fatal("玄关弟子不应在客户端角色名表中")
	}
}

// 2. 怪物名→外形按客户端名表/别名解析：刍狗/山贼/野狼分别对应 25004/32035/23001。
func TestMonsterShapesMatchClientNames(t *testing.T) {
	enemies := buildXuanGuanEnemiesProfession(&dungeoncfg.XuanGuanLevelConfig{
		Level: 1, MonsterCount: 3, Monsters: []string{"刍狗", "山贼", "野狼"},
	})
	if len(enemies) != 3 {
		t.Fatalf("第 1 层应生成 3 只，实得 %d", len(enemies))
	}
	want := map[string]int32{"刍狗": 25004, "山贼": 32035, "野狼": 23001}
	for _, e := range enemies {
		exp, ok := want[e.Name]
		if !ok {
			t.Fatalf("意外的怪物名 %q", e.Name)
		}
		if e.Shape != exp {
			t.Fatalf("%s 外形应为 %d，实得 %d", e.Name, exp, e.Shape)
		}
	}
}

// 3. 各分段生成的所有单位外形都必须是客户端真实存在的模型；人形只用 10001~10008。
func TestGeneratedShapesExistInClient(t *testing.T) {
	valid := xuanGuanShapeSet()
	for _, level := range []int32{1, 21, 41, 61, 81} {
		enemies := buildXuanGuanEnemiesProfession(&dungeoncfg.XuanGuanLevelConfig{
			Level: level, MonsterCount: 5,
			Monsters: []string{"刍狗", "山贼", "野狼", "妖狐", "骷髅兵"},
		})
		if len(enemies) == 0 {
			t.Fatalf("第 %d 层未生成敌人", level)
		}
		for _, e := range enemies {
			if !valid[e.Shape] {
				t.Fatalf("第%d层 %s 外形 %d 不在客户端角色表中", level, e.Name, e.Shape)
			}
			if e.Faction != "" && (e.Shape < 10001 || e.Shape > 10008) {
				t.Fatalf("第%d层人形 %s 外形 %d 超出弟子模型段", level, e.Name, e.Shape)
			}
		}
	}
}
