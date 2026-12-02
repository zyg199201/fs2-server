package fs2server

// parseFightCmd（pid=325 上行解析器）单测。
// 现网真实布局（2026-12-02 08:40 抓包逐字节实证 + Python 基线 stub_login.py:8539 同款）：
// [i32 pid=325][i32 op_id][u32-len str cmd][u32-len str skill][u32-len str force][u32-len str order]
// login.go 分发约定 payload 含 pid 头原样传入——旧测试喂"无 pid 头的设计格式"
// 曾让解析器偏移 bug 逃过测试（真机 325 全部解析失败），本文件 fixture 必须带 pid 头。

import (
	"bytes"
	"testing"
)

// buildFightPayload 按现网布局拼一个合法 325 payload（含 pid 头）。
func buildFightPayload(opID int32, cmd, skillID, force, order string) []byte {
	p := i32LE(325)
	p = append(p, i32LE(opID)...)
	p = append(p, strLE(cmd)...)
	p = append(p, strLE(skillID)...)
	p = append(p, strLE(force)...)
	p = append(p, strLE(order)...)
	return p
}

func TestParseFightCmd_OK(t *testing.T) {
	// 普攻：cmd="attack"、skill_id="attack"，目标 force/order（fight_info.lua.dec:1035）
	c, ok := parseFightCmd(buildFightPayload(42, "attack", "attack", "1", "13"))
	if !ok {
		t.Fatal("普攻包应解析成功")
	}
	if c.OpID != 42 || c.Action != "attack" || c.SkillID != "attack" || c.Force != 1 || c.Order != 13 {
		t.Fatalf("普攻字段不符: %+v", c)
	}

	// 防御：cmd="defense"、skill_id="defense"、force=0,order=0（fight_operate_mgr.lua.dec:79）
	c, ok = parseFightCmd(buildFightPayload(7, "defense", "defense", "0", "0"))
	if !ok {
		t.Fatal("防御包应解析成功")
	}
	if c.OpID != 7 || c.Action != "defense" || c.SkillID != "defense" || c.Force != 0 || c.Order != 0 {
		t.Fatalf("防御字段不符: %+v", c)
	}

	// 技能：cmd="skill" + 任意 skill_id，目标寻址用 force/order
	c, ok = parseFightCmd(buildFightPayload(-1, "skill", "s1002001", "2", "31"))
	if !ok {
		t.Fatal("技能包应解析成功")
	}
	if c.OpID != -1 || c.Action != "skill" || c.SkillID != "s1002001" || c.Force != 2 || c.Order != 31 {
		t.Fatalf("技能字段不符: %+v", c)
	}
}

// TestParseFightCmd_RealWorldBytes 用 2026-12-02 08:40:05 真机抓包的原始字节
// （len=39：玩家 100003 选技能 1510303 打 force=2/order=18）做回归——
// 这是钉死"偏移错 4 字节"根因的那条包。
func TestParseFightCmd_RealWorldBytes(t *testing.T) {
	raw := []byte{
		0x45, 0x01, 0x00, 0x00, // pid=325
		0xa3, 0x86, 0x01, 0x00, // op_id=100003
		0x05, 0x00, 0x00, 0x00, 's', 'k', 'i', 'l', 'l', // cmd
		0x07, 0x00, 0x00, 0x00, '1', '5', '1', '0', '3', '0', '3', // skill_id
		0x01, 0x00, 0x00, 0x00, '2', // force
		0x02, 0x00, 0x00, 0x00, '1', '8', // order
	}
	c, ok := parseFightCmd(raw)
	if !ok {
		t.Fatalf("真机抓包应解析成功（旧实现把 op_id 当字符串长度必炸）")
	}
	if c.OpID != 100003 || c.Action != "skill" || c.SkillID != "1510303" || c.Force != 2 || c.Order != 18 {
		t.Fatalf("真机抓包字段不符: %+v", c)
	}
}

func TestParseFightCmd_ShortPayload(t *testing.T) {
	// 连 pid+op_id 的 8 字节都不够
	for _, p := range [][]byte{nil, {}, {1, 2, 3}, {1, 2, 3, 4, 5, 6, 7}} {
		if _, ok := parseFightCmd(p); ok {
			t.Fatalf("短包 %v 不应解析成功", p)
		}
	}
}

func TestParseFightCmd_TruncatedString(t *testing.T) {
	// 长度前缀声称的字节数超出剩余 payload（含 u32 超大值 0xFFFFFFFF）
	p := i32LE(325)
	p = append(p, i32LE(1)...)
	p = append(p, strLE("attack")...)
	p = append(p, []byte{4, 0, 0, 0, 'a'}...) // skill_id 声称 4 字节只给 1 字节
	if _, ok := parseFightCmd(p); ok {
		t.Fatal("截断字符串不应解析成功")
	}

	p2 := i32LE(325)
	p2 = append(p2, i32LE(1)...)
	p2 = append(p2, []byte{0xff, 0xff, 0xff, 0xff}...) // cmd 长度前缀 = u32 最大值
	if _, ok := parseFightCmd(p2); ok {
		t.Fatal("超长长度前缀不应解析成功")
	}
}

func TestParseFightCmd_UnknownCmd(t *testing.T) {
	// 白名单外命令（含空串）一律 ok=false，忽略
	for _, cmd := range []string{"run", "Attack", "attackx", ""} {
		if _, ok := parseFightCmd(buildFightPayload(1, cmd, "attack", "1", "1")); ok {
			t.Fatalf("未知命令 %q 不应解析成功", cmd)
		}
	}
}

func TestParseFightCmd_NonUTF8(t *testing.T) {
	// cmd 字节非法 UTF-8 → 畸形包（cmd 内容区在 pid+op 头 8 字节之后）
	p := buildFightPayload(1, "attack", "attack", "1", "1")
	copy(p[12:13], []byte{0xff})
	if _, ok := parseFightCmd(p); ok {
		t.Fatal("非 UTF-8 cmd 不应解析成功")
	}

	// skill_id 非法 UTF-8 同样拒绝
	p2 := i32LE(325)
	p2 = append(p2, i32LE(1)...)
	p2 = append(p2, strLE("attack")...)
	p2 = append(p2, []byte{2, 0, 0, 0, 0xc3, 0x28}...) // 非法 UTF-8 序列
	p2 = append(p2, strLE("1")...)
	p2 = append(p2, strLE("1")...)
	if _, ok := parseFightCmd(p2); ok {
		t.Fatal("非 UTF-8 skill_id 不应解析成功")
	}
}

func TestParseFightCmd_BadNumStr(t *testing.T) {
	// force/order 非数字字符串 → 畸形包（客户端传 tostring(int)，不应出现）
	if _, ok := parseFightCmd(buildFightPayload(1, "attack", "attack", "x", "1")); ok {
		t.Fatal("force 非数字不应解析成功")
	}
	if _, ok := parseFightCmd(buildFightPayload(1, "attack", "attack", "1", "abc")); ok {
		t.Fatal("order 非数字不应解析成功")
	}
}

func TestParseFightCmd_Whitelist(t *testing.T) {
	// 十值白名单逐一可通过
	for _, cmd := range []string{"attack", "skill", "defense", "item", "auto", "escape", "hold", "summon", "fabao", "catch"} {
		if _, ok := parseFightCmd(buildFightPayload(1, cmd, cmd, "0", "0")); !ok {
			t.Fatalf("白名单命令 %q 应解析成功", cmd)
		}
	}
}

// 防御 i32LE/strLE 复用正确性：合法包总长与字段逐段对齐（bytes 引用防 import 报错）
func TestParseFightCmd_Layout(t *testing.T) {
	p := buildFightPayload(1, "hold", "hold", "0", "0")
	// 4(pid)+4(op) + (4+4)+(4+4) + (4+1)+(4+1) = 34（cmd/skill_id="hold" 各 4 字节，force/order="0" 各 1 字节）
	if len(p) != 34 {
		t.Fatalf("payload 布局长度不符: %d", len(p))
	}
	if !bytes.Equal(p[0:4], []byte{0x45, 0x01, 0x00, 0x00}) {
		t.Fatal("payload 应以 pid=325 小端头开始")
	}
	if !bytes.Equal(p[8:12], []byte{4, 0, 0, 0}) {
		t.Fatal("cmd 长度前缀应为小端 4")
	}
}
