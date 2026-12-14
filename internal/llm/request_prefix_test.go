package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
)

// Compare compact outbound JSON in wire order, including the closing array
// delimiter. This measures byte reuse potential, not a provider's token cache.
func TestResponsesRequestPrefix(t *testing.T) {
	const cold = `{"role":"user","content":"inspect"}`
	const refill = cold + `,{"role":"assistant","tool_calls":[
 {"id":"b","type":"function","function":{"name":"zoom","arguments":"{}"}},
 {"id":"a","type":"function","function":{"name":"audit","arguments":"{}"}}]},
 {"role":"tool","tool_call_id":"a","content":"checked"},
 {"role":"tool","tool_call_id":"b","content":"zoomed"}`
	const next = refill + `,{"role":"assistant","content":"done"},{"role":"user","content":"continue"}`
	build := func(role, permission, tool, history string) []byte {
		t.Helper()
		raw := fmt.Sprintf(`{"model":"synthetic","prompt_cache_key":"fixed","messages":[
 {"role":"system","content":"role=%s permission=%s context=v1"},%s],
 "tools":[{"type":"function","function":{"name":"%s","parameters":{"type":"object"}}},
 {"type":"function","function":{"name":"audit","parameters":{"type":"object"}}}]}`, role, permission, history, tool)
		wire, err := chatRequestToResponses("synthetic", []byte(raw), false)
		if err != nil {
			t.Fatal(err)
		}
		return wire
	}
	baseline := build("manager", "read", "zoom", cold)
	for _, tc := range []struct{ role, permission, tool string }{
		{"worker", "read", "zoom"}, {"manager", "write", "zoom"}, {"manager", "read", "search"},
	} {
		wire := build(tc.role, tc.permission, tc.tool, cold)
		var body struct {
			Input []struct{ Content []struct{ Text string } }
			Tools []struct{ Name string }
		}
		if err := json.Unmarshal(wire, &body); err != nil {
			t.Fatal(err)
		}
		want := "role=" + tc.role + " permission=" + tc.permission + " context=v1"
		if bytes.Equal(wire, baseline) || len(body.Input) != 2 || len(body.Input[0].Content) != 1 || body.Input[0].Content[0].Text != want ||
			len(body.Tools) != 2 || body.Tools[0].Name != tc.tool || body.Tools[1].Name != "audit" {
			t.Fatalf("stale instructions or tool order for %v", tc)
		}
	}
	previous := baseline
	previousCount := 0
	var static []byte
	for _, stage := range []struct {
		name, history string
		count         int
	}{
		{"cold", cold, 2}, {"refill", refill, 6}, {"next", next, 8},
	} {
		request := func() []byte { return build("manager", "read", "zoom", stage.history) }
		wire := request()
		for i := 1; i < 3; i++ {
			if !bytes.Equal(wire, request()) {
				t.Fatalf("%s: repeated request changed", stage.name)
			}
		}
		var body struct {
			Input               []json.RawMessage
			Instructions, Tools json.RawMessage
			Model               string
			Key                 string `json:"prompt_cache_key"`
		}
		if err := json.Unmarshal(wire, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Input) != stage.count || body.Model != "synthetic" || body.Key != "fixed" {
			t.Fatalf("%s: unexpected model, key or input count", stage.name)
		}
		if stage.history == next {
			for i, want := range []string{"role=manager permission=read context=v1", "inspect", "function_call:b:zoom", "function_call:a:audit", "function_call_output:a:checked", "function_call_output:b:zoomed", "done", "continue"} {
				var item struct {
					Type, Name, Output string
					ID                 string `json:"call_id"`
					Content            []struct{ Text string }
				}
				if err := json.Unmarshal(body.Input[i], &item); err != nil {
					t.Fatal(err)
				}
				got := item.Type + ":" + item.ID + ":" + item.Name + item.Output
				if item.Type == "message" && len(item.Content) == 1 {
					got = item.Content[0].Text
				}
				if got != want {
					t.Errorf("input[%d]=%q want %q", i, got, want)
				}
			}
		}
		fixed := bytes.Join([][]byte{body.Input[0], body.Instructions, body.Tools}, nil)
		if static == nil {
			static = fixed
		}
		if !bytes.Equal(static, fixed) {
			t.Fatal("instructions or tools changed")
		}
		n := 0
		for n < len(previous) && n < len(wire) && previous[n] == wire[n] {
			n++
		}
		field := "none"
		if stage.name == "cold" {
			if !bytes.Equal(previous, wire) {
				t.Fatal("switching back changed cold request")
			}
		} else {
			if n >= len(previous) || n >= len(wire) || previous[n] != ']' || wire[n] != ',' {
				t.Fatalf("%s: unexpected divergence at %d", stage.name, n)
			}
			field = fmt.Sprintf("input[%d]", previousCount)
		}
		t.Logf("%s prefix=%d first=%s static=%d", stage.name, n, field, len(static))
		previous = wire
		previousCount = len(body.Input)
	}
}
