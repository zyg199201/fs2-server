package social

import (
	"fs2server/internal/assets"
	"io"
	"log"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// 禁词词表路径。embedfs.go 的 `//go:embed all:embed` 锚定工程根目录，
// 因此从根包读取时要带 `embed/` 前缀。
const (
	forbidKeywordsPath = "embed/forbid_keywords.txt"
	forbidRegxPath     = "embed/forbid_regx.txt"
	forbidChatPath     = "embed/forbid_chat.txt"
)

// gbkDecoder 把词表从 GBK/GB18030 解成 UTF-8。
//
// 词表是原版素材，**编码是 GBK 不是 UTF-8**（实测 forbid_chat.txt 首行
// `[Ccａ3c3ａ3e3]` 里的 Ｃ/ｃ 是 GBK 两字节 A3C3/A3E3，即 U+FF23/U+FF43）。
// Go 的 regexp 要求 pattern 是合法 UTF-8，不解码的话含中文/全角的行一律
// "invalid UTF-8" 编译失败。用 GB18030（GBK 的超集）解码，冷门字更稳。
var gbkDecoder = simplifiedchinese.GB18030.NewDecoder()

// decodeForbidTable 必要时把词表字节转成 UTF-8。
// 只对"不是合法 UTF-8"的内容做转换，避免将来换成 UTF-8 词表后被二次误译。
func decodeForbidTable(name string, raw []byte) string {
	if utf8.Valid(raw) {
		return string(raw)
	}
	out, err := gbkDecoder.Bytes(raw)
	if err != nil {
		log.Printf("forbid: %s GBK 解码失败 %v，按原字节降级", name, err)
		return string(raw)
	}
	return string(out)
}

// ForbidFilter 禁词过滤器，三份内嵌词表（客户端原样拷贝，不做二次加工）：
//
//	embed/forbid_keywords.txt  单行、逗号分隔的词表，纯子串匹配
//	embed/forbid_regx.txt      每行一个正则（Go RE2）
//	embed/forbid_chat.txt      每行一个正则（聊天专用）
//
// 词表是原版素材，个别正则可能使用 RE2 不支持的语法（回溯、断言等）。
// 编译失败只 log 并跳过该行，绝不 panic —— 服务端不能因为一个词表坏行起不来。
type ForbidFilter struct {
	keywords []string

	regx    []*regexp.Regexp
	regxSrc []string // 与 regx 下标对齐的原始正则文本，命中时用于日志定位

	chat    []*regexp.Regexp
	chatSrc []string

	// 正则编译失败被跳过的行数，按文件分开记账，便于核对词表健康度。
	regxSkipped int
	chatSkipped int
}

// LoadForbidFilter 从 embedfs 读三份词表并编译正则。
// 返回的过滤器永远非 nil（词表缺失时是空过滤器），调用方不必判 nil。
func LoadForbidFilter() *ForbidFilter {
	f := &ForbidFilter{}

	if raw, ok := loadForbidFile(forbidKeywordsPath); ok {
		f.keywords = splitForbidKeywords(decodeForbidTable(forbidKeywordsPath, raw))
	}
	f.regx, f.regxSrc, f.regxSkipped = loadForbidRegx(forbidRegxPath)
	f.chat, f.chatSrc, f.chatSkipped = loadForbidRegx(forbidChatPath)

	log.Printf("forbid: 关键词 %d 条，正则 %d 条（跳过编译失败 %d），聊天正则 %d 条（跳过 %d）",
		len(f.keywords), len(f.regx), f.regxSkipped, len(f.chat), f.chatSkipped)
	return f
}

// Hit 判断 msg 是否命中禁词。命中时返回 true 与命中来源，
// 来源带前缀 keyword: / regx: / chat:，可直接进日志。
//
// 顺序：先扫子串词表（最省），再扫两份正则。
func (f *ForbidFilter) Hit(msg string) (bool, string) {
	if f == nil || msg == "" {
		return false, ""
	}
	for _, kw := range f.keywords {
		if kw != "" && strings.Contains(msg, kw) {
			return true, "keyword:" + kw
		}
	}
	for i, re := range f.regx {
		if re.MatchString(msg) {
			return true, "regx:" + f.regxSrc[i]
		}
	}
	for i, re := range f.chat {
		if re.MatchString(msg) {
			return true, "chat:" + f.chatSrc[i]
		}
	}
	return false, ""
}

// KeywordCount 已加载的关键词条数（测试与启动核对用）。
func (f *ForbidFilter) KeywordCount() int { return len(f.keywords) }

// RegxCount 已加载并编译成功的 forbid_regx.txt 正则条数。
func (f *ForbidFilter) RegxCount() int { return len(f.regx) }

// ChatCount 已加载并编译成功的 forbid_chat.txt 正则条数。
func (f *ForbidFilter) ChatCount() int { return len(f.chat) }

// SkippedRegxCount 编译失败被跳过的正则行数（regx + chat 合计）。
func (f *ForbidFilter) SkippedRegxCount() int { return f.regxSkipped + f.chatSkipped }

// RegxSources 返回编译成功的 regx 原始文本，供测试定位"第一行是什么"。
func (f *ForbidFilter) RegxSources() []string { return f.regxSrc }

// loadForbidFile 读一份内嵌词表的原始字节，读不到时 log 并返回 ok=false。
func loadForbidFile(path string) ([]byte, bool) {
	h, err := assets.EmbedAll.Open(path)
	if err != nil {
		log.Printf("forbid: 读 %s 失败: %v", path, err)
		return nil, false
	}
	defer h.Close()
	b, err := io.ReadAll(h)
	if err != nil {
		log.Printf("forbid: 读 %s 内容失败: %v", path, err)
		return nil, false
	}
	return b, true
}

// splitForbidKeywords 解析单行逗号分隔词表。
// 词表是原版素材，存在首尾空格（如 "温家宝 "），统一 TrimSpace 后丢空项。
func splitForbidKeywords(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		kw := strings.TrimSpace(p)
		if kw == "" {
			continue
		}
		out = append(out, kw)
	}
	return out
}

// loadForbidRegx 解析"每行一个正则"的词表，空行跳过，编译失败 log 后跳过。
func loadForbidRegx(path string) (re []*regexp.Regexp, src []string, skipped int) {
	raw, ok := loadForbidFile(path)
	if !ok {
		return nil, nil, 0
	}
	text := decodeForbidTable(path, raw)
	re = make([]*regexp.Regexp, 0, 16)
	src = make([]string, 0, 16)
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		pat := strings.TrimSpace(line)
		if pat == "" {
			continue
		}
		r, err := regexp.Compile(pat)
		if err != nil {
			skipped++
			log.Printf("forbid: %s 第 %d 条正则编译失败，跳过: %v", path, len(re)+skipped, err)
			continue
		}
		re = append(re, r)
		src = append(src, pat)
	}
	return re, src, skipped
}
