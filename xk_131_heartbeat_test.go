package fs2server

// xk_131_heartbeat_test.go —— 316 单向心跳必须静默丢弃的守卫。
//
// 2026-12-03 真机：服务端对 316 rpc_server_timeframe 回零值，客户端收到后再发
// 297 rpc_client_timeframe，297 又触发 316，形成无限循环（单场刷出 38 万次），
// 主界面 UI 被拖死、灵兽头像点不开。Python 基线明确 "no reply by design"。

import (
	"strings"
	"testing"
	"time"
)

func TestTimeframeHeartbeatNoReply(t *testing.T) {
	srv := NewServer(nil)
	sess, ch := captureSession(t, srv)
	// 316 的 4 个参数（时间/帧等），handleRPC 只解析 pid，不校验参数
	p := append(le32t(316), le32t(0)...)
	p = append(p, le32t(0)...)
	p = append(p, le32t(0)...)
	p = append(p, le32t(0)...)
	srv.handleRPC(sess, 316, p)
	select {
	case got := <-ch:
		t.Fatalf("316 心跳不应回包（会造成 316→297→316 死循环），收到 pid=%d", payloadPID(got))
	case <-time.After(300 * time.Millisecond):
	}
}

// TestSkullCountUsesCmd75 骷髅数必须走战斗命令 75（客户端硬编码 bout=999 +
// param_list），用 50 会被当成"剩余 N 回合"且数量显示不出来。
func TestSkullCountUsesCmd75(t *testing.T) {
	srv := NewServer(nil)
	sess, ch := captureSession(t, srv)
	srv.Fight().pushSkullCount(sess, 100005, 6)
	select {
	case p := <-ch:
		msg := string(p)
		if !strings.Contains(msg, "75,100005,6") {
			t.Fatalf("骷髅数应发 75,uid,n，实得 %q", msg)
		}
		if strings.Contains(msg, "kulou") {
			t.Fatalf("骷髅数不应走 50/52 kulou addon，实得 %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到骷髅数包")
	}
}
