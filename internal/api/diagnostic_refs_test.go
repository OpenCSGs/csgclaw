package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"csgclaw/internal/diagnostics"
	"csgclaw/internal/im"
)

func TestDiagnosticBundleReferencesRepeatedValuesLosslessly(t *testing.T) {
	service := im.NewServiceFromBootstrap(im.Bootstrap{CurrentUserID: im.AdminUserID, Users: []im.User{{ID: im.AdminUserID, Role: "admin"}}, Rooms: []im.Room{{ID: "room", Members: []string{im.AdminUserID}}}})
	record := service.Diagnostics().Begin("room", "source", "", "manager", "turn-references")
	record.Running()
	tools := []any{map[string]any{
		"name":        "gitlab/merge_request~list",
		"description": strings.Repeat("Lists merge requests with <html> & unicode 合并请求. ", 20),
		"parameters":  map[string]any{"$ref": "#/definitions/query", "definitions": map[string]any{"query": map[string]any{"type": "object"}}},
	}}
	instructions := strings.Repeat("system instructions ", 40)
	captured := []map[string]any{
		{"request_id": "one", "body": map[string]any{"tools": tools, "instructions": instructions, "input": "small repeated input", "max": json.Number("9007199254740993")}},
		{"request_id": "two", "body": map[string]any{"tools": tools, "instructions": instructions, "input": "small repeated input", "max": json.Number("1.000000000000000000001")}},
		{"request_id": "one", "body": map[string]any{"response": map[string]any{"tools": tools}}},
	}
	for _, value := range captured {
		record.Capture("model.runtime_request", value)
	}
	record.Finish("succeeded")
	server := httptest.NewServer((&Handler{im: service}).Routes())
	defer server.Close()
	response, err := http.Get(server.URL + "/api/v1/rooms/room/diagnostics/" + record.Snapshot().ID + "/bundle?download=1")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body := readDiagnosticZIP(t, response)
	if got := bytes.Count(body, []byte("with <html> & unicode 合并请求")); got != 20 {
		t.Fatalf("tool schema should be exported once with readable text, found %d description repeats", got)
	}
	if bytes.Count(body, []byte(`{"`+diagnosticRefKey+`":`)) != 3 || bytes.Count(body, []byte("small repeated input")) != 2 {
		t.Fatalf("only repeated large values should become references:\n%s", body)
	}

	exported := decodeNumbersForTest(t, body)
	resolved := resolveDiagnosticRefsForTest(t, exported, exported).(map[string]any)
	context := resolved["turns"].([]any)[0].(map[string]any)["context"].([]any)
	requests := []any{}
	for _, item := range context {
		if entry := item.(map[string]any); entry["kind"] == "model.runtime_request" {
			requests = append(requests, entry["data"])
		}
	}
	if len(requests) != len(captured) {
		t.Fatalf("requests=%d", len(requests))
	}
	for i, value := range captured {
		if want := decodeNumbersForTest(t, diagnostics.Protect(value)); !reflect.DeepEqual(requests[i], want) {
			t.Fatalf("request %d changed after resolving references", i)
		}
	}
}

func TestDiagnosticEncoderEscapesLiteralReferenceKeys(t *testing.T) {
	large := strings.Repeat("repeated payload ", 20)
	literal := map[string]any{diagnosticRefKey: "/a"}
	shared := map[string]any{"marker": literal, "escaped": map[string]any{"$$diagnostic_ref": "/b", "other": true}, "text": large}
	original := map[string]any{"a": shared, "b": shared, "literal": literal, "lookalike": map[string]any{"diagnostic_ref": "/a"}}
	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := newDiagnosticEncoder().Encode(&out, raw, ""); err != nil {
		t.Fatal(err)
	}
	if got := bytes.Count(out.Bytes(), []byte(`{"`+diagnosticRefKey+`":`)); got != 1 {
		t.Fatalf("only the generated reference should use the marker, found %d:\n%s", got, out.Bytes())
	}
	exported := decodeNumbersForTest(t, out.Bytes())
	if got := resolveDiagnosticRefsForTest(t, exported, exported); !reflect.DeepEqual(got, decodeNumbersForTest(t, raw)) {
		t.Fatalf("resolved value changed:\n%s", out.Bytes())
	}
}

func decodeNumbersForTest(t *testing.T, raw []byte) any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func resolveDiagnosticRefsForTest(t *testing.T, root, value any) any {
	t.Helper()
	switch v := value.(type) {
	case map[string]any:
		if target, ok := v[diagnosticRefKey].(string); ok && len(v) == 1 {
			current := root
			for _, token := range strings.Split(target, "/")[1:] {
				token = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
				switch node := current.(type) {
				case map[string]any:
					current = node[token]
				case []any:
					index, err := strconv.Atoi(token)
					if err != nil {
						t.Fatalf("invalid reference %s", target)
					}
					current = node[index]
				default:
					t.Fatalf("invalid reference %s", target)
				}
			}
			return resolveDiagnosticRefsForTest(t, root, current)
		}
		result := map[string]any{}
		for key, item := range v {
			if strings.HasPrefix(key, "$$") && strings.TrimLeft(key, "$") == diagnosticRefKey[1:] {
				key = key[1:]
			}
			result[key] = resolveDiagnosticRefsForTest(t, root, item)
		}
		return result
	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = resolveDiagnosticRefsForTest(t, root, item)
		}
		return result
	}
	return value
}
