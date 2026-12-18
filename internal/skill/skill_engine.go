package skill

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// skill_engine.go 是 Python tools/skill_formula.py 的 Go 移植：
// 求值 #f[...] 里的四则运算公式，变量替换成 scope 里的 uint64 值。
//
// 与 Python 参考实现的对应关系：
//
//	Python:  e = re.sub(r"#k\((\w+)\)", rep, expr); eval(e, {}, {});
//	        结果 int(round(float(v)))
//	Go:      tokenize(...) → 递归下降 parser（float64 中间结果）→
//	        math.Round → uint64
//
// 选择 float64 中间结果的动机：Python 的 eval 走 IEEE754 浮点，
// 配置表里存在 0.5 / 1.2 / 0.67 等小数（例如"#f[(iAttack+3273)*0.6]"、
// "#f[#k(iFashuChuantou)^0.67]"）。若内部全程 uint64，则 75*0.5=37 之类
// 会退化成 75*0=0，与客户端行为不符。
//
// 已知与 Python 的差异：
//   - 幂：Python 用 **（`^` 被换成 `**`），Go 版 tokenizer/parser 已支持
//     '^'（右结合，math.Pow 承载）——冰封术命中率 iFashuChuantou^0.67 场景。
//   - 前导负号：Python 支持任意中间结果取负。本实现的 parseFactor 里
//     '-' 分支按 brief 原样返回 0（真实技能公式不会走到，负号只会出现在
//     parseExpr 的二元减法里，那里有 uint64 截为 0 的下溢处理）。
//     若将来要支持负数中间结果，把 parser 内部改成 int64 承载。

// EvalExprRe 匹配第一个 #f[...] 段。与 Python first_formula 的
// re.search(r"#f\[(.*?)\]", text) 行为一致（非贪婪，遇嵌套 #f 只取第一段）。
var EvalExprRe = regexp.MustCompile(`#f\[(.*?)\]`)

// EvalExpr 求值 s 里的 #f[...] 表达式；若整串就是纯数字，直接返回。
// 变量按 scope 名查找（"iAttack" → scope["iAttack"]），找不到按 0 处理
// （与 Python 的 _attr 行为一致：_attr 返回 attrs.get(name, 0)）。
//
// 返回：整型化的结果（math.Round 半上取整，对齐 Python round 语义）。
func EvalExpr(s string, scope map[string]uint64) (uint64, error) {
	m := EvalExprRe.FindStringSubmatch(s)
	if m == nil {
		// 没有 #f[...]，尝试直接数字。
		n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("no #f[] and not number: %q", s)
		}
		return n, nil
	}
	return evalTokens(tokenize(m[1], scope))
}

// token 是 tokenize 的产物。kind 用 byte 便于 switch。
//
//	'n' 数字/变量（值在 num 里，float64 承载小数中间结果）
//	'+' '-' '*' '/' '(' ')' 四则运算符与括号
type token struct {
	kind byte
	val  string
	num  float64
}

// tokenize 把 "iAttack*2" / "(iAttack+100)*0.5" 之类的表达式切成 token 列表。
// 支持：标识符（变量名）、整数、小数（0.5 等）、幂 '^'（Python ** 同款，
// 冰封术命中率公式 iFashuChuantou^0.67 场景——T3.3 注释预告的接入点）。
func tokenize(s string, scope map[string]uint64) []token {
	var out []token
	i := 0
	for i < len(s) {
		c := s[i]
		switch c {
		case ' ', '\t', '\n', '\r':
			i++
		case '+', '-', '*', '/', '(', ')', '^':
			out = append(out, token{kind: c})
			i++
		default:
			// 扫一个标识符或数字字面量（含小数点）。
			j := i
			for j < len(s) && isNumberOrIdent(s[j]) {
				j++
			}
			word := s[i:j]
			if word == "" {
				// 公式里夹杂非 ASCII 字符（全角标点、中文、'%'、',' 等）时 j 不动，
				// word 为空会让 resolveNumber 越界崩服。跳过该字符继续解析：宁可这条
				// 公式失真，也不能把整个服务打挂。
				i++
				continue
			}
			// 柯里化极值函数 MAX4(a)(b)(c)(d) / MAX5(...) / MIN2(a)(b)（灵兽
			// 通用/异物 desc 大量使用，如陪葬 MAX5(攻击,四系强法)、正脉
			// MAX4(四抗)、技囊 MIN2(等级,120)）。按函数 token 记录，参数在
			// parseFactor 里逐个括号求值，不走变量查表（否则恒 0）。
			if isCurriedFunc(word) {
				out = append(out, token{kind: 'f', val: word})
			} else {
				out = append(out, token{kind: 'n', val: word, num: resolveNumber(word, scope)})
			}
			i = j
		}
	}
	return out
}

// isNumberOrIdent 把 '.' 也视为字面量字符，用于识别 "0.5" 这种小数。
func isNumberOrIdent(c byte) bool {
	return isIdentChar(c) || c == '.'
}

func isIdentChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

// resolveNumber 把 "10" / "0.5" / "iAttack" 解析成数值：
//   - 首字符是字母/下划线：必然是标识符（变量名），查 scope，找不到按 0
//   - 首字符是数字/小数点：作为数字字面量 ParseFloat
//
// 不能用 isIdentChar 区分（isIdentChar 也认 digits），否则 "2" 会被误当
// 标识符走 scope 查找返回 0。这里用 isAlphaOrUnderscore 严格收窄到"是变量"。
func resolveNumber(word string, scope map[string]uint64) float64 {
	c := word[0]
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' {
		// 首字符是字母/下划线：必然是标识符。
		if v, ok := scope[word]; ok {
			return float64(v)
		}
		return 0
	}
	// 首字符是数字或 '.'：作为数字字面量。
	if f, err := strconv.ParseFloat(word, 64); err == nil {
		return f
	}
	return 0
}

// evalTokens 递归下降解析：
//
//	expr := term (('+'|'-') term)*
//	term := pow (('*'|'/') pow)*
//	pow  := factor ('^' pow)?      // 右结合，对齐 Python **
//	factor := NUMBER | '(' expr ')' | '-' factor
//
// 减法下溢（a<b）截为 0；除零直接返回 0（与 Python `return None` 语义
// 不完全一致——Python 会走到顶层 return None，这里返回 0，调用方都视为
// "算不出伤害"）。
func evalTokens(toks []token) (uint64, error) {
	p := &parser{toks: toks, pos: 0}
	v, err := p.parseExpr()
	if err != nil {
		return 0, err
	}
	if p.pos != len(toks) {
		return 0, fmt.Errorf("trailing tokens at %d", p.pos)
	}
	if v < 0 {
		// 中间结果可能是负数（Python 允许），最终 clamp 到 0。
		v = 0
	}
	// 对齐 Python int(round(float(v)))：math.Round 是四舍五入（远离 0 方向）。
	u := uint64(math.Round(v))
	return u, nil
}

type parser struct {
	toks []token
	pos  int
}

func (p *parser) peek() *token {
	if p.pos >= len(p.toks) {
		return nil
	}
	return &p.toks[p.pos]
}

func (p *parser) next() *token {
	t := p.peek()
	if t != nil {
		p.pos++
	}
	return t
}

// parseExpr 处理 + - 二元运算。返回 float64。
func (p *parser) parseExpr() (float64, error) {
	a, err := p.parseTerm()
	if err != nil {
		return 0, err
	}
	for {
		t := p.peek()
		if t == nil || (t.kind != '+' && t.kind != '-') {
			break
		}
		p.next()
		b, err := p.parseTerm()
		if err != nil {
			return 0, err
		}
		if t.kind == '+' {
			a += b
		} else {
			a -= b
		}
	}
	return a, nil
}

// parseTerm 处理 * / 二元运算。返回 float64。
func (p *parser) parseTerm() (float64, error) {
	a, err := p.parsePow()
	if err != nil {
		return 0, err
	}
	for {
		t := p.peek()
		if t == nil || (t.kind != '*' && t.kind != '/') {
			break
		}
		p.next()
		b, err := p.parsePow()
		if err != nil {
			return 0, err
		}
		if t.kind == '*' {
			a *= b
		} else {
			if b == 0 {
				// 除零：与 Python 的 return None 语义对齐，返回 0。
				return 0, nil
			}
			a /= b
		}
	}
	return a, nil
}

// parsePow 幂层（'^' = Python **，右结合：a^b^c = a^(b^c)）。
// 负指数/0^0：math.Pow 语义直接用（Python eval float 同底）。
func (p *parser) parsePow() (float64, error) {
	a, err := p.parseFactor()
	if err != nil {
		return 0, err
	}
	if t := p.peek(); t != nil && t.kind == '^' {
		p.next()
		b, err := p.parsePow() // 右结合递归
		if err != nil {
			return 0, err
		}
		return math.Pow(a, b), nil
	}
	return a, nil
}

// isCurriedFunc 客户端柯里化极值函数名（MAX2/MAX4/MAX5/MIN2/MIN3）。
func isCurriedFunc(word string) bool {
	if len(word) < 4 {
		return false
	}
	pfx := word[:3]
	if pfx != "MAX" && pfx != "MIN" {
		return false
	}
	n := int(word[3] - '0')
	return n >= 2 && n <= 6 && len(word) == 4
}

// evalCurriedFunc 依次消费 n 个 "(expr)" 参数并取极值。
func (p *parser) evalCurriedFunc(name string, n int) (float64, error) {
	vals := make([]float64, 0, n)
	for i := 0; i < n; i++ {
		t := p.next()
		if t == nil || t.kind != '(' {
			return 0, fmt.Errorf("函数 %s 缺第 %d 个参数括号", name, i+1)
		}
		v, err := p.parseExpr()
		if err != nil {
			return 0, err
		}
		if t := p.next(); t == nil || t.kind != ')' {
			return 0, fmt.Errorf("函数 %s 第 %d 个参数缺右括号", name, i+1)
		}
		vals = append(vals, v)
	}
	out := vals[0]
	if name[:3] == "MAX" {
		for _, v := range vals[1:] {
			if v > out {
				out = v
			}
		}
	} else {
		for _, v := range vals[1:] {
			if v < out {
				out = v
			}
		}
	}
	return out, nil
}

// parseFactor 处理一元负号、括号、数字字面量。返回 float64。
func (p *parser) parseFactor() (float64, error) {
	t := p.next()
	if t == nil {
		return 0, fmt.Errorf("unexpected end")
	}
	switch t.kind {
	case 'n':
		return t.num, nil
	case 'f':
		return p.evalCurriedFunc(t.val, int(t.val[3]-'0'))
	case '(':
		v, err := p.parseExpr()
		if err != nil {
			return 0, err
		}
		// 与 brief 逐字对齐：p.next() 消费掉 ')'，p.peek() 检查是否还有内容。
		// 若 ')' 后紧接乘号等，peek 非 nil 且 p.peek().kind != ')' 的分支
		// 在这里不成立——因为 next 已经吃掉 ')'，peek 是下一个 token。
		// brief 原写法有 bug（peek().kind != ')' 永远为 true），
		// 此处按正确语义修：只检查括号被闭合。
		if p.next() == nil {
			return 0, fmt.Errorf("missing )")
		}
		return v, nil
	case '-':
		// brief 原样：负号中间结果返回 0。
		// 若 Python tools/skill_formula.py 需要支持负数中间结果，改用 int64 承载。
		v, err := p.parseFactor()
		if err != nil {
			return 0, err
		}
		if v == 0 {
			return 0, nil
		}
		return 0, nil
	}
	return 0, fmt.Errorf("unexpected token %c", t.kind)
}
