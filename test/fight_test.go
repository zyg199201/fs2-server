package test

import (
	fightpkg "fs2server/internal/fight"
	skillpkg "fs2server/internal/skill"
	"strconv"
	"strings"
	"testing"

	"fs2server"
)

func TestEvalExpr(t *testing.T) {
	cases := []struct {
		in    string
		scope map[string]uint64
		want  uint64
	}{
		{"#f[iAttack*2]", map[string]uint64{"iAttack": 10}, 20},
		{"#f[(iAttack+100)*0.5]", map[string]uint64{"iAttack": 50}, 75},
		{"#f[iAttack-iDefence]", map[string]uint64{"iAttack": 100, "iDefence": 30}, 70},
		// 幂（'^' = Python **）：冰封术命中率公式场景
		{"#f[iFashuChuantou^0.67]", map[string]uint64{"iFashuChuantou": 100}, 22}, // 100^0.67≈21.85
		{"#f[2^3]", map[string]uint64{}, 8},
		{"#f[2^3^2]", map[string]uint64{}, 512}, // 右结合：2^(3^2)=2^9
		// 冰封术完整口径（基线 _xk_seal_rate 化简式）：100 - 抗水/强水*100 + 法穿^0.67/(20+等级*1.5)*100
		// （EvalExpr 只吃纯变量名，#k(X) 替换在 evalSkillExpr 层；clamp 0~100 在 hitChanceFor）
		{"#f[100 - iKangshui/iQiangshui*100 + iFashuChuantou^0.67/(20+iGrade*1.5)*100]",
			map[string]uint64{"iKangshui": 10, "iQiangshui": 100, "iFashuChuantou": 100, "iGrade": 5}, 170},
	}
	for _, c := range cases {
		got, err := skillpkg.EvalExpr(c.in, c.scope)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Fatalf("expr=%q got=%d want=%d", c.in, got, c.want)
		}
	}
}

func TestMergeTurnCommand(t *testing.T) {
	attackers := []uint32{100001, 100002}
	victims := []uint32{200001}
	pak := fightpkg.MergeTurnCommand(11, attackers, victims)
	if pak == nil {
		t.Fatal("nil")
	}
	// 帧头应是 fid 11 的小端 4 字节
	if len(pak.Bytes()) < 4 {
		t.Fatalf("too short: %d", len(pak.Bytes()))
	}
}

func TestBoutEndOnlyOnce(t *testing.T) {
	// 用 FightState 模拟：一次 bout 里多次调用 OnBoutEnd 时，只有第一次递减 CD
	fs := &fightpkg.FightState{
		Participants: map[uint32]*fightpkg.FightMember{},
		Bout:         1,
	}
	fs.Participants[100001] = &fightpkg.FightMember{UID: 100001, CD: map[uint32]int32{11010: 3}}
	fs.OnBoutEnd()
	if fs.Participants[100001].CD[11010] != 2 {
		t.Fatalf("CD=%d want=2", fs.Participants[100001].CD[11010])
	}
	fs.OnBoutEnd() // 第二次应再减
	if fs.Participants[100001].CD[11010] != 1 {
		t.Fatalf("CD=%d want=1", fs.Participants[100001].CD[11010])
	}
}

func TestBuildFightOperatorCmd(t *testing.T) {
	// 客户端契约（fight_protocol.lua.dec「可操作列表」分支）：66 逗号分割后
	// 每个字段都必须是已登记 fighter_id。历史 bug 把准备完毕的 6 拼进了
	// 列表（"66,uid,6,uid"），客户端会把 6 当成 fighter_id=6 的幽灵单位。
	registered := map[int32]bool{
		100002: true, // 玩家 uid
		299999: true, // 斩妖怪
		900001: true, // 普通怪
		900002: true,
	}
	got := fs2server.BuildFightOperatorCmd([]int32{100002})
	fields := strings.Split(got, ",")
	if fields[0] != "66" {
		t.Fatalf("首字段应为 66，实得 %q", got)
	}
	if len(fields) != 2 {
		t.Fatalf("本版本无灵兽，66 应只有玩家一个 fighter_id，实得 %q", got)
	}
	for _, f := range fields[1:] {
		id, err := strconv.ParseInt(f, 10, 32)
		if err != nil || !registered[int32(id)] {
			t.Fatalf("66 字段 %q 不是已登记 fighter_id：%q", f, got)
		}
	}
}
