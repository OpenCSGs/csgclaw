package dsh

import (
	"strings"
	"testing"
)

func TestNativeTurnsHideSyntheticContextAndTornTail(t *testing.T) {
	raw := `{"version":3}
{"type":"turn/start","seq":10,"data":{"turn":1}}
{"type":"user/message","seq":11,"data":{"role":"user","source":{"kind":"plugin"},"content":[{"type":"text","text":"synthetic context"}]}}
{"type":"user/message","seq":12,"data":{"role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"hello"}]}}
{"type":"assistant/message","seq":13,"data":{"message":{"content":[{"type":"reasoning","text":"private reasoning"},{"type":"text","text":"world"}]}}}
{"type":"turn/end","seq":14,"data":{"turn":1}}
{"type":"turn/start","seq":15,"data":{"turn":2}}
{"type":"assistant/message","seq":16,"data"`
	got, err := decodeNativeTurns(t.Context(), strings.NewReader(raw))
	if err != nil || len(got) != 1 || got[0].Input != "hello" || got[0].Output != "world" {
		t.Fatalf("turns = %#v, %v", got, err)
	}
}
