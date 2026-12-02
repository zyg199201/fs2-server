package fs2server

// fightcmd.go — pid=325 上行战斗指令解析器。
// 现网真实包格式（2026-12-02 08:40 抓包 len=39 逐字节实证 + Python 基线
// stub_login.py:8539-8545 同款）：
//
//	[i32 pid=325][i32 op_id][u32-len str cmd][u32-len str skill][u32-len str force][u32-len str order]
//
// login.go 的分发约定是 payload 含 pid 头原样传入（全部 handler 都从 offset 4
// 起读参数），所以 op_id 在 offset 4、字符串从 offset 8 起。
// 客户端源头 rpc_server_fight_cmd(ctx, tostring(op_id), tostring(cmd_id), ...)
// （fight_info.lua.dec:960），cmd 是英文操作名；目标寻址用 force/order 而非 fighter_id。
// 注意：cmd="fabao"/"summon" 时 op 是玩家 uid，skill 字段是法宝/灵兽 id——
// 法宝本身不是操作者，客户端从不出 op=法宝 的 325（fight_fabao_wnd.lua.dec:31）。

import (
	"encoding/binary"
	"strconv"
	"unicode/utf8"
)

// FightCmd 是 325 上行解析结果（设计 §3.1）。
type FightCmd struct {
	OpID    int32
	Action  string
	SkillID string
	Force   int32
	Order   int32
}

// fightCmdWhitelist 是 cmd 字段的十值白名单（客户端 fight_const CMD_*）。
var fightCmdWhitelist = map[string]bool{
	"attack": true, "skill": true, "defense": true, "item": true, "auto": true,
	"escape": true, "hold": true, "summon": true, "fabao": true, "catch": true,
}

// readU32Str 严格读取 [u32 长度][字节] 字符串，返回 (值, 新偏移, 是否成功)。
// 长度前缀不完整或声称长度超出剩余字节均判失败；与 login.go 的 readStrLE 同构，
// 但 readStrLE 无法区分"空串"与"截断"，畸形包判定需要显式失败语义，故本文件新写。
func readU32Str(p []byte, pos int) (string, int, bool) {
	if pos < 0 || pos+4 > len(p) {
		return "", pos, false
	}
	n := int(binary.LittleEndian.Uint32(p[pos : pos+4]))
	pos += 4
	// uint64 比较：32 位平台上 int(0xFFFFFFFF) 会变 -1 绕过判界导致 panic
	if uint64(n) > uint64(len(p)-pos) {
		return "", pos, false
	}
	return string(p[pos : pos+n]), pos + n, true
}

// parseFightCmd 解析 pid=325 上行 payload（含 pid 头，见文件头注释）。
// 畸形包（短包、截断、超长长度前缀、非 UTF-8、force/order 非数字）与白名单外 cmd 一律返回 ok=false；
// 忽略与日志由调用侧（T1.2）处理，本函数只判真假。
func parseFightCmd(payload []byte) (FightCmd, bool) {
	var c FightCmd
	// 最短合法包：pid(4) + op_id(4) + 四个 u32 长度前缀(16) = 24 字节。
	// 这里只挡明显的短包，字段级截断由 readU32Str 判。
	if len(payload) < 8 {
		return FightCmd{}, false
	}
	c.OpID = readI32(payload, 4)

	pos := 8
	var ok bool

	if c.Action, pos, ok = readU32Str(payload, pos); !ok || !fightCmdWhitelist[c.Action] {
		return FightCmd{}, false
	}
	if c.SkillID, pos, ok = readU32Str(payload, pos); !ok || !utf8.ValidString(c.SkillID) {
		return FightCmd{}, false
	}
	var forceStr, orderStr string
	if forceStr, pos, ok = readU32Str(payload, pos); !ok || !utf8.ValidString(forceStr) {
		return FightCmd{}, false
	}
	if orderStr, _, ok = readU32Str(payload, pos); !ok || !utf8.ValidString(orderStr) {
		return FightCmd{}, false
	}

	force, err := strconv.ParseInt(forceStr, 10, 32)
	if err != nil {
		return FightCmd{}, false
	}
	order, err := strconv.ParseInt(orderStr, 10, 32)
	if err != nil {
		return FightCmd{}, false
	}
	c.Force, c.Order = int32(force), int32(order)
	return c, true
}
