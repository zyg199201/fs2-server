// cmd/fsreplay/main_test.go —— 合成样本测试（设计 §4.8 任务 5.1 验证口径）：
// 用现有 composer（fightbuilder.WireBuilder）产出一回合完整命令流 → 按 .fsrep
// 格式打包（leonink XOR 加密 + FSRE 头）→ ParseReplay 解析 → 断言分桶与消息
// 序列与输入一致；另覆盖 GBK 路径、脱敏开关与畸形输入。
package main

import (
	"fmt"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"

	"fs2server"
	"fs2server/internal/fightbuilder"
)

// buildTurnString 用真实 composer 产出一回合命令流串（含 W6 20 回合结束收尾）。
// 序列化镜像根包 BuildFightMsg 的 ","/";" 拼接（去掉 321 帧封装——.fsrep 存的是裸消息流）。
func buildTurnString(t *testing.T, casterID int32, skillID string, noCast bool, damage int32, die bool) string {
	t.Helper()
	b := fightbuilder.NewWireBuilder(casterID, skillID)
	if noCast {
		b.MarkNoCast()
	} else if err := b.Cast([]int32{900001}, 2, 13); err != nil {
		t.Fatal(err)
	}
	b.Damage(900001, damage, "hp", false, true)
	pct := int32(74)
	b.Percent(900001, "iHpPercent", pct)
	if die {
		if err := b.Die(900001); err != nil {
			t.Fatal(err)
		}
	}
	cmds, err := b.Build(true)
	if err != nil {
		t.Fatal(err)
	}
	parts := make([]string, len(cmds))
	for i, c := range cmds {
		fs := make([]string, len(c))
		for j, v := range c {
			fs[j] = fmt.Sprint(v)
		}
		parts[i] = strings.Join(fs, ",")
	}
	return strings.Join(parts, ";")
}

// packFSREP 按 .fsrep 格式打包并加密（save_replay_msg 的 Go 侧镜像）。
func packFSREP(t *testing.T, coding, server string, heroID int32, msgStream string) []byte {
	t.Helper()
	head := "FSRE;" +
		fmt.Sprintf("coding,%s;", coding) +
		fmt.Sprintf("录像信息,服务器,%s;", server) +
		fmt.Sprintf("录像信息,人物ID,%d;", heroID)
	return xorLeonink([]byte(head + msgStream + ";"))
}

// flatten 桶平铺回消息序列（分桶断言的输入侧参照）。
func flatten(r *Replay) []string {
	var out []string
	for _, t := range r.Turns {
		out = append(out, t...)
	}
	return out
}

func TestXorLeoninkSymmetric(t *testing.T) {
	plain := []byte("FSRE;coding,gbk;测试")
	got := xorLeonink(xorLeonink(plain))
	if string(got) != string(plain) {
		t.Fatalf("XOR 非对称还原: %q", got)
	}
	// 与真机样本一致的第一性校验："FSRE;" 的密文恰为 spike 实证的真机样本
	// 头部字节 2a 36 3d 2b 52（= "FSRE;"^"leonin"）
	enc := xorLeonink([]byte("FSRE;"))
	if string(enc) != "\x2a\x36\x3d\x2b\x52" {
		t.Fatalf("FSRE; 密文应恰为真机样本头部字节: %q", enc)
	}
	// 对称性：密文再过一遍密钥还原明文
	if string(xorLeonink(enc)) != "FSRE;" {
		t.Fatalf("解密应还原 FSRE;: %q", xorLeonink(enc))
	}
}

func TestParseSyntheticTwoTurns(t *testing.T) {
	// 回合 1：完整施法壳（7/11/12/1/13/3/4/15/2/8/20），带死亡
	turn1 := buildTurnString(t, 100001, "1110103", false, -1289, true)
	// 回合 2：DOT tick 壳（无 11/12/13）
	turn2 := buildTurnString(t, 100001, "_xk_tick", true, -66, false)
	raw := packFSREP(t, "utf8", "测试服", 100001, turn1+";"+turn2+";")

	r, err := ParseReplay(raw)
	if err != nil {
		t.Fatal(err)
	}
	// 头部
	if r.Coding != "utf8" {
		t.Fatalf("coding=%q 期望 utf8", r.Coding)
	}
	if len(r.Info) != 2 || r.Info[0].Key != "服务器" || r.Info[0].Value != "测试服" ||
		r.Info[1].Key != "人物ID" || r.Info[1].Value != "100001" {
		t.Fatalf("录像信息不符: %+v", r.Info)
	}
	// 分桶：两回合 → 两桶；每桶以 20 回合结束收尾
	if len(r.Turns) != 2 {
		t.Fatalf("桶数 %d 期望 2", len(r.Turns))
	}
	for i, turn := range r.Turns {
		last := strings.Split(turn[len(turn)-1], ",")[0]
		if last != "20" {
			t.Fatalf("桶 %d 末条首列 %q 期望 20", i+1, last)
		}
	}
	// 消息序列与输入一致（平铺比对）
	want := strings.Split(turn1+";"+turn2+";", ";")
	want = want[:len(want)-1] // 尾随空段
	if got := flatten(r); len(got) != len(want) {
		t.Fatalf("消息数 %d 期望 %d", len(got), len(want))
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("第 %d 条不符: %q 期望 %q", i+1, got[i], want[i])
			}
		}
	}
	// 解码语义：复用 fs2server.DecodeMsgs 验证 composer 意图存活
	cmds1 := fs2server.DecodeMsgs(strings.Join(r.Turns[0], ";"))
	casts := fs2server.CastsIn(cmds1)
	if len(casts) != 1 || casts[0].Caster != 100001 || casts[0].Skill != "1110103" ||
		casts[0].Force != 2 || casts[0].Order != 13 {
		t.Fatalf("13 放法不符: %+v", casts)
	}
	dmg := fs2server.DamagesIn(cmds1)
	if len(dmg) != 1 || dmg[0].Target != 900001 || dmg[0].Value != -1289 {
		t.Fatalf("4 加血不符: %+v", dmg)
	}
	if dies := fs2server.DeathsIn(cmds1); len(dies) != 1 || dies[0] != 900001 {
		t.Fatalf("死亡不符: %v", dies)
	}
	// tick 壳：无 13
	if casts2 := fs2server.CastsIn(fs2server.DecodeMsgs(strings.Join(r.Turns[1], ";"))); len(casts2) != 0 {
		t.Fatalf("tick 壳不应有 13 放法: %+v", casts2)
	}
}

func TestParseGBKCoding(t *testing.T) {
	// gbk 录像：中文命令名直通段（65 战斗目的为 UTF-8 特例，此处用录像信息中文名验证转码）
	turn := buildTurnString(t, 100001, "1110103", false, -10, false)
	head := "FSRE;coding,gbk;录像信息,服务器,电信一区;录像信息,人物ID,100003;"
	bodyGBK, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(head + turn + ";"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseReplay(xorLeonink(bodyGBK))
	if err != nil {
		t.Fatal(err)
	}
	if r.Coding != "gbk" {
		t.Fatalf("coding=%q 期望 gbk", r.Coding)
	}
	if len(r.Info) != 2 || r.Info[0].Value != "电信一区" {
		t.Fatalf("GBK 录像信息转码不符: %+v", r.Info)
	}
	if len(r.Turns) != 1 || len(r.Turns[0]) == 0 {
		t.Fatalf("GBK 桶不符: %v", r.Turns)
	}
}

func TestSummaryRedact(t *testing.T) {
	turn := buildTurnString(t, 100001, "1110103", false, -1289, true)
	r, err := ParseReplay(packFSREP(t, "utf8", "cn1", 100001, turn))
	if err != nil {
		t.Fatal(err)
	}
	// 只检查消息行（"  " 缩进）：头部录像信息（人物ID 等）是文件元数据，不脱敏
	msgLines := func(sum string) string {
		var lines []string
		for _, ln := range strings.Split(sum, "\n") {
			if strings.HasPrefix(ln, "  ") {
				lines = append(lines, ln)
			}
		}
		return strings.Join(lines, "\n")
	}
	sum := msgLines(Summary(r, true))
	if strings.Contains(sum, "-1289") || strings.Contains(sum, "100001") ||
		strings.Contains(sum, "900001") {
		t.Fatalf("脱敏输出泄漏数值:\n%s", sum)
	}
	if !strings.Contains(sum, "加血") || !strings.Contains(sum, "放法") {
		t.Fatalf("脱敏输出缺命令名:\n%s", sum)
	}
	full := msgLines(Summary(r, false))
	if !strings.Contains(full, "-1289") {
		t.Fatalf("全量输出应含伤害值:\n%s", full)
	}
}

// TestSummaryGBKFallback 混合编码兜底回归（评审意见 1）：utf8 头 + 消息流中
// 名字字段为 GBK 字节（真机实证：mini 客户端录的服务器 321 GBK 流原样拼接），
// 摘要须按 GBK 转码显示而非乱码。
func TestSummaryGBKFallback(t *testing.T) {
	nameGBK, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("独孤向彤"))
	if err != nil {
		t.Fatal(err)
	}
	msg := "62,900001," + string(nameGBK) + ",1,2,9," // string() 携带非 UTF-8 字节
	r, err := ParseReplay(packFSREP(t, "utf8", "cn1", 100001, msg))
	if err != nil {
		t.Fatal(err)
	}
	sum := Summary(r, true)
	if !strings.Contains(sum, "添加战士") || !strings.Contains(sum, "独孤向彤") {
		t.Fatalf("GBK 名字字段应转码显示:\n%s", sum)
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, err := ParseReplay([]byte("not encrypted at all")); err == nil {
		t.Fatal("缺 FSRE 头应报错")
	}
	if _, err := ParseReplay(xorLeonink([]byte("FSRE;nocoding;"))); err == nil {
		t.Fatal("缺 coding 段应报错")
	}
}

func TestParseNoTurnEndTail(t *testing.T) {
	// 无 20 收尾的残流（官方样本边界）：尾桶不丢
	raw := packFSREP(t, "utf8", "cn1", 100001, "60,1,1,1002,0,0,0")
	r, err := ParseReplay(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Turns) != 1 || len(r.Turns[0]) != 1 {
		t.Fatalf("残流分桶不符: %v", r.Turns)
	}
}
