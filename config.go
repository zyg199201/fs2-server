package fs2server

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// config.go —— server.ini 的读写。
//
// 客户端侧的 E:\封神2\server.ini（124 字节）是行式格式，**不是** "key=value"：
//
//	*104001 cn1 127.0.0.1,127.0.0.1,127.0.0.1 19800 1 dx 0
//	-中文 104001
//	+127.0.0.1,127.0.0.1,127.0.0.1 19800
//	$release_area:cn
//
// 服务端那份是给自己看的，走标准 ini（key=value）。两份格式互不兼容，
// 本文件只负责服务端这份。ini 解析用标准库手写，`=` / `:` 两种分隔都接受
// （对齐 proto/rpc_cfg.go:splitKV 的做法），不引入第三方依赖。

const (
	defaultServerAddr  = "0.0.0.0:19800"
	defaultServerID    = int32(104001) // stub_login.py:64 SERVER_ID，来自客户端 server.ini 的 *104001
	defaultPlayersDir  = "players"
	defaultAccountsDir = "accounts"
	defaultLogDir      = "logs"
	// defaultGmAddr 是 GM 邮件发放控制台的 HTTP 监听地址（仅本机访问，不做鉴权）。
	defaultGmAddr = "127.0.0.1:19810"
)

// ServerConfig 是服务端的运行参数。
type ServerConfig struct {
	Addr        string // 监听地址，默认 "0.0.0.0:19800"
	ServerID    int32  // 104001，对齐 stub_login.py:64
	PlayersDir  string // 角色存档目录，默认 "players"
	AccountsDir string // 账号表目录，默认 "accounts"（与 PlayersDir 分开：后者会被测试/运维重定向）
	LogDir      string // 日志目录，默认 "logs"
	// GmAddr 是 GM 邮件发放控制台 HTTP 监听地址，默认 "127.0.0.1:19810"（仅本机）。
	// 置空串 "off" 可关闭 GM 控制台。
	GmAddr string
	// GmToken 是 GM 后台口令（请求头 X-GM-Token）。为空表示未配置，启动时生成随机值
	// 并写入日志/ini。若 GmAddr 对外监听（非 127.0.0.1），口令必填，否则接口一律 401。
	GmToken string
}

// LoadConfig 读一份 ini。
// 读不到或不是合法的 ini 都返回错误，由调用方决定是自动生成默认值还是终止。
func LoadConfig(path string) (*ServerConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: 读 %s: %w", path, err)
	}
	kv, err := parseIni(raw)
	if err != nil {
		return nil, err
	}
	cfg := DefaultConfig()
	if v, ok := kv["addr"]; ok && v != "" {
		cfg.Addr = v
	}
	if v, ok := kv["server_id"]; ok && v != "" {
		id, err := strconv.ParseInt(v, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("config: server_id=%q 不是整数: %w", v, err)
		}
		cfg.ServerID = int32(id)
	}
	if v, ok := kv["players_dir"]; ok && v != "" {
		cfg.PlayersDir = v
	}
	if v, ok := kv["accounts_dir"]; ok && v != "" {
		cfg.AccountsDir = v
	}
	if v, ok := kv["log_dir"]; ok && v != "" {
		cfg.LogDir = v
	}
	if v, ok := kv["gm_addr"]; ok {
		cfg.GmAddr = v // 允许 "off" 关闭 GM 控制台
	}
	if v, ok := kv["gm_token"]; ok {
		cfg.GmToken = v // 空串表示未配置，由启动流程生成
	}
	return cfg, nil
}

// DefaultConfig 返回一份全默认值的配置。
func DefaultConfig() *ServerConfig {
	return &ServerConfig{
		Addr:        defaultServerAddr,
		ServerID:    defaultServerID,
		PlayersDir:  defaultPlayersDir,
		AccountsDir: defaultAccountsDir,
		LogDir:      defaultLogDir,
		GmAddr:      defaultGmAddr,
	}
}

// SaveDefault 把默认配置写成 server.ini（首次启动自动生成，见计划文档 §7）。
// 父目录不存在时先建。
func (c *ServerConfig) SaveDefault(path string) error {
	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	cfg := c
	if cfg == nil {
		cfg = DefaultConfig()
	}
	var b strings.Builder
	b.WriteString("# fs2_server 服务端配置（自动生成）\n")
	b.WriteString("# 注意：客户端那份 E:\\封神2\\server.ini 是行式格式（*104001 cn1 ...），与本文件不通用。\n")
	b.WriteString("# 19800 与原版 Python 模拟器冲突风险，并行调试时用 -addr 或改 ini。\n")
	b.WriteString(fmt.Sprintf("addr=%s\n", cfg.Addr))
	b.WriteString(fmt.Sprintf("server_id=%d\n", cfg.ServerID))
	b.WriteString(fmt.Sprintf("players_dir=%s\n", cfg.PlayersDir))
	b.WriteString(fmt.Sprintf("log_dir=%s\n", cfg.LogDir))
	gmAddr := cfg.GmAddr
	if gmAddr == "" {
		gmAddr = defaultGmAddr
	}
	b.WriteString("# GM 后台监听地址（默认仅本机 127.0.0.1；置 off 关闭）\n")
	b.WriteString(fmt.Sprintf("gm_addr=%s\n", gmAddr))
	if cfg.GmToken != "" {
		b.WriteString("# GM 后台口令（请求头 X-GM-Token；留空则每次启动随机生成）\n")
		b.WriteString(fmt.Sprintf("gm_token=%s\n", cfg.GmToken))
	} else {
		b.WriteString("# GM 后台口令（留空则每次启动随机生成，日志里可见）\n# gm_token=\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// PersistGmToken 把已生成的口令写回 ini，避免每次重启都换口令（浏览器 localStorage
// 里的旧 token 会全部失效，GM 每次都要去日志里抄）。
//
// 行为：文件里已有非注释的 `gm_token=<值>` 就不动（尊重用户手配）；有 SaveDefault
// 写的占位注释 `# gm_token=` 就替换它；都没有就追加一行。写失败由调用方记日志。
func (c *ServerConfig) PersistGmToken(path string) error {
	if c == nil || c.GmToken == "" || path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	txt := string(raw)
	line := "gm_token=" + c.GmToken
	// 已有实值：逐行判断，忽略注释行。
	for _, ln := range strings.Split(txt, "\n") {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "#") || t == "" {
			continue
		}
		if strings.HasPrefix(t, "gm_token=") && strings.TrimSpace(strings.TrimPrefix(t, "gm_token=")) != "" {
			return nil
		}
	}
	if strings.Contains(txt, "# gm_token=") {
		txt = strings.Replace(txt, "# gm_token=", line, 1)
	} else {
		if !strings.HasSuffix(txt, "\n") {
			txt += "\n"
		}
		txt += line + "\n"
	}
	return os.WriteFile(path, []byte(txt), 0o644)
}

// parseIni 解析 ini 文本：`#` / `;` 开头的行是注释，`=` / `:` 两种分隔都接受。
func parseIni(raw []byte) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		k, v, ok := splitIniKV(line)
		if !ok {
			continue
		}
		out[k] = v
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("config: 解析失败: %w", err)
	}
	return out, nil
}

// splitIniKV 在第一个 `=` 或 `:` 处分隔（哪个靠前用哪个），与 proto/rpc_cfg.go:splitKV 同策略。
func splitIniKV(line string) (string, string, bool) {
	ie := strings.Index(line, "=")
	ic := strings.Index(line, ":")
	switch {
	case ie < 0 && ic < 0:
		return "", "", false
	case ie < 0:
		ie = ic
	case ic < 0 || ie < ic:
		ic = ie
	}
	if ie <= 0 {
		return "", "", false
	}
	return strings.TrimSpace(line[:ie]), strings.TrimSpace(line[ie+1:]), true
}
