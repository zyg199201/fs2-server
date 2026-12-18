package test

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"fs2server/internal/protocol"
)

type rc4Case struct {
	Seed  uint32 `json:"seed"`
	Input string `json:"input"`
	Hex   string `json:"hex"`
}

func TestRC4MatchesPython(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("golden", "rc4.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []rc4Case
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}

	for i, c := range cases {
		r := proto.NewRC4(c.Seed)
		got := r.Transform([]byte(c.Input))
		if hex.EncodeToString(got) != c.Hex {
			t.Fatalf("case %d seed=0x%08x mismatch:\n got=%s\nwant=%s",
				i, c.Seed, hex.EncodeToString(got), c.Hex)
		}
	}
}
