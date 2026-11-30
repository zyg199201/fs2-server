package proto

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"fmt"
)

// proto/rc4_session.go —— 上行 RC4 与握手 chunk2（RSA key chunk）。
//
// 时序与约束全部来自 stub_login.py 第 1-32 行的 4 条"重要"注释：
//
//	重要 2：RC4 **只加密上行 payload，下行不加密**；seed 就是 chunk2 明文前 4 字节
//	        （C++ 层与 Lua 层各 XOR 一次同一个 0xfa381194，两次抵消）。
//	重要 4：上行帧是 [4:len][pid][args...]（TCP 会粘包），RC4 只作用在 payload。
//
// seed 恒为 0 是**实测值**：stub_login.py:7469 是 `seed = 0`。
// 因此 wire API 把 seed 做成显式参数（而不是隐式状态）：握手在拿到 chunk2 之前
// 不存在 RC4，不能在任何地方偷偷建一个。
//
// 握手时序（stub_login.py:7483-7485 的 handle()）：连接建立后服务端**先发**
// chunk0 = [4:len=8][8 字节随机]；客户端回两块（128B 签名块 + 8B challenge）；
// 服务端回 128 字节垃圾（state1 验签必然失败 → 客户端 patch 接管 → 落 state=3）；
// 之后到 chunk2 之间的 rpc_server_verify(60) / request_login_key(62) /
// use_login_key(63) 是**未加密明文**（此时 self.rc4 is None）；收到 chunk2 之后的
// 第一帧才建 RC4。这段主循环是 Task 22b 的事，本文件只提供构件。

// NewKeyChunk 构造握手 chunk2：明文 = [u32 seed LE][randBytes 字节随机]，
// 用客户端公钥（由 prikeyPEM 推出的配对公钥）做 PKCS1v15 加密。
// 客户端用 CLIENT_PRIKEY 私钥解密后取明文前 4 字节作为 RC4 seed。
// 参考 stub_login.py:7467-7474 的 send_key_chunk。
//
// prikeyPEM 是 embed/rsa_client_prikey.pem；randBytes 对应 Python 版的 os.urandom(60)。
// 返回值是加密后的密文（长度 = 密钥模长），调用方直接用 encode_chunk 发出。
func NewKeyChunk(seed uint32, prikeyPEM []byte, randBytes int) ([]byte, error) {
	if randBytes < 0 {
		return nil, fmt.Errorf("rc4: randBytes 为负数 %d", randBytes)
	}
	plain := make([]byte, 4+randBytes)
	binary.LittleEndian.PutUint32(plain[:4], seed)
	if randBytes > 0 {
		if _, err := rand.Read(plain[4:]); err != nil {
			return nil, fmt.Errorf("rc4: 生成随机段失败: %w", err)
		}
	}
	pub, err := parseClientPubkey(prikeyPEM)
	if err != nil {
		return nil, err
	}
	cipher, err := rsa.EncryptPKCS1v15(rand.Reader, pub, plain)
	if err != nil {
		return nil, fmt.Errorf("rc4: PKCS1v15 加密失败（明文 %d 字节超过密钥上限 %d-11）: %w",
			len(plain), pub.N.BitLen()/8, err)
	}
	return cipher, nil
}

// UplinkDecrypt 对上行 payload 做 RC4 变换。
// rc4 == nil 表示"还没拿到 chunk2"（对应 stub_login.py:7448 `if self.rc4 is None:
// return payload`），此时**原样返回**，不建立任何 RC4。
//
// 注意 seed==0 不等于"未建立"：stub_login.py:7469 的 seed 恒为 0，
// 所以判定依据只能是 rc4 是否为 nil，不能拿 seed 值当开关。
func UplinkDecrypt(rc4 *RC4, payload []byte) []byte {
	if rc4 == nil {
		return payload
	}
	return rc4.Transform(payload)
}
