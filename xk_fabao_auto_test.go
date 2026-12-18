package fs2server

// xk_fabao_auto_test.go —— 法宝自动施放的守卫。
//
// 数据口径：8 个法宝 desc 标「自动释放」（101~107、110），2 个标「需占用
// 人物回合主动使用」（108 化血神刀、109 定风珠）。自动型走 fabaoAutoCast，
// 主动型必须被前缀判定拦下，不能被自动放出去。

import (
	skillpkg "fs2server/internal/skill"
	"strings"
	"testing"
)

func TestFabaoAutoSkillID(t *testing.T) {
	cases := []struct {
		typeID, jingjie uint32
		want            string
	}{
		{101, 1, "1810101"},
		{102, 2, "1810202"},
		{110, 3, "1811003"},
		{110, 9, "1811004"}, // 只有 4 级，越界钳到 4
		{105, 0, "1810501"}, // 0 级钳到 1
	}
	for _, c := range cases {
		if got := fabaoAutoSkillID(c.typeID, c.jingjie); got != c.want {
			t.Errorf("fabaoAutoSkillID(%d,%d)=%q，期望 %q", c.typeID, c.jingjie, got, c.want)
		}
	}
	if got := fabaoAutoSkillID(999, 1); got != "" {
		t.Errorf("非法 typeid 应返回空，实得 %q", got)
	}
}

func TestFabaoAutoFlagByDesc(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	auto := map[string]bool{
		"1810101": true, "1810201": true, "1810301": true, "1810401": true,
		"1810501": true, "1810601": true, "1810701": true, "1811001": true,
	}
	manual := map[string]bool{"1810801": true, "1810901": true}
	for sid := range auto {
		if s := data.ByID[sid]; s == nil || !strings.HasPrefix(s.Desc, "自动") {
			t.Errorf("%s 应为自动型（desc 前缀「自动」），实得 %+v", sid, s)
		}
	}
	for sid := range manual {
		if s := data.ByID[sid]; s == nil || !strings.HasPrefix(s.Desc, "主动") {
			t.Errorf("%s 应为主动型（desc 前缀「主动」），实得 %+v", sid, s)
		}
	}
}
