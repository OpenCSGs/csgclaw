package dsh

import (
	"encoding/json"
	"io"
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

func TestNativeTurnsReadPastLargeSessionPrefix(t *testing.T) {
	record := `{"type":"metadata","data":"` + strings.Repeat("x", 1<<20) + "\"}\n"
	prefix := make([]io.Reader, 65, 66)
	for i := range prefix {
		prefix[i] = strings.NewReader(record)
	}
	prefix = append(prefix, strings.NewReader(`{"type":"turn/start","data":{"turn":2}}
{"type":"assistant/message","data":{"message":{"content":"after the large prefix"}}}
{"type":"turn/end","data":{"turn":2}}
`))
	got, err := decodeNativeTurns(t.Context(), io.MultiReader(prefix...))
	if err != nil || len(got) != 1 || got[0].ID != "2" || got[0].Output != "after the large prefix" {
		t.Fatalf("turns = %#v, %v", got, err)
	}
}

func TestNativeToolsMatchByCallID(t *testing.T) {
	raw := `{"type":"turn/start","data":{"turn":1}}
{"type":"tool/call","seq":1,"data":{"callId":"a","name":"bash","arguments":"{\"command\":\"pwd\"}"}}
{"type":"tool/call","seq":2,"data":{"callId":"b","name":"lookup","arguments":{"q":"find"}}}
{"type":"tool/result","seq":3,"data":{"message":{"content":[{"type":"tool-result","toolCallId":"b","isError":true,"content":[{"type":"text","text":"missing"}]},{"type":"tool-result","toolCallId":"a","content":[{"type":"text","text":"directory"},{"type":"reasoning","text":"hidden"}]}]}}}
{"type":"turn/end","data":{"turn":1}}
`
	turns, err := decodeNativeTurns(t.Context(), strings.NewReader(raw))
	if err != nil || len(turns) != 1 || len(turns[0].Tools) != 2 {
		t.Fatal("missing tools", err)
	}
	a, b := turns[0].Tools[0], turns[0].Tools[1]
	if a.ID != "a" || a.Name != "bash" || b.ID != "b" || b.Status != "failed" {
		t.Fatal("wrong order or status")
	}
	data, _ := json.Marshal(a)
	if !strings.Contains(string(data), "pwd") || !strings.Contains(string(data), "directory") || strings.Contains(string(data), "hidden") {
		t.Fatal("wrong tool preview")
	}
}
