package fs2server

import (
	"testing"

	"github.com/vmihailenco/msgpack/v5"
)

// TestMailboxMsgpackRoundTrip 验证 Mailbox 随 PlayerState 走 msgpack 存档不丢字段。
func TestMailboxMsgpackRoundTrip(t *testing.T) {
	st := &PlayerState{UID: 100003}
	st.EnsureMailbox()
	st.Mailbox = append(st.Mailbox, MailItem{
		MailID: 1, Time: 1700000000, From: "系统", Subject: "测试补偿", Body: "请查收",
		Attach: []MailAttach{{AttachID: 1, Type: "4", CType: "RW01001", Amount: 5, Name: "某道具"}},
	})
	b, err := msgpack.Marshal(st)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back PlayerState
	if err := msgpack.Unmarshal(b, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(back.Mailbox) != 1 {
		t.Fatalf("roundtrip 丢失邮件: %+v", back.Mailbox)
	}
	m := back.Mailbox[0]
	if m.MailID != 1 || m.From != "系统" || m.Subject != "测试补偿" || m.Body != "请查收" {
		t.Fatalf("邮件字段不匹配: %+v", m)
	}
	if len(m.Attach) != 1 || m.Attach[0].CType != "RW01001" || m.Attach[0].Amount != 5 || m.Attach[0].Name != "某道具" {
		t.Fatalf("附件字段不匹配: %+v", m.Attach)
	}
}

// TestEnsureMailboxNilSafe 老档 Mailbox 为 nil，EnsureMailbox 后可直接 append。
func TestEnsureMailboxNilSafe(t *testing.T) {
	st := &PlayerState{}
	if st.Mailbox != nil {
		t.Fatalf("新档 Mailbox 应为 nil")
	}
	st.EnsureMailbox()
	st.Mailbox = append(st.Mailbox, MailItem{MailID: 7})
	if len(st.Mailbox) != 1 {
		t.Fatal("EnsureMailbox 未生效")
	}
}
