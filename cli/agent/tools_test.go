package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"csgclaw/cli/command"
)

func TestToolCommands(t *testing.T) {
	puts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/agents/a/tools" {
			t.Error(r.URL.Path)
		}
		if r.Method == http.MethodPut {
			puts++
			var req struct {
				Authorize string
				Version   string `json:"resource_version"`
				States    map[string]bool
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Version != "v1" || req.Authorize != "shell_tool" || !req.States["shell_tool"] {
				t.Errorf("bad grant: %#v", req)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"resource_version":"v1","fixed_tools":["request_user_input"],"tools":[{"id":"shell_tool","enabled":false,"requires_authorization":true}]}`))
	}))
	defer server.Close()
	var out bytes.Buffer
	run := &command.Context{Program: "csgclaw", Stdout: &out, Stderr: &out, HTTPClient: server.Client()}
	for _, tc := range []struct {
		args []string
		fail bool
	}{
		{[]string{"list", "--id", "a"}, false},
		{[]string{"show", "--id", "a", "--name", "shell_tool"}, false},
		{[]string{"disable", "--id", "a", "--name", "request_user_input"}, true},
		{[]string{"enable", "--id", "a", "--name", "shell_tool"}, true},
		{[]string{"enable", "--id", "a", "--name", "shell_tool", "--authorize"}, false},
	} {
		err := cmd{}.runTool(context.Background(), run, tc.args, command.GlobalOptions{Endpoint: server.URL})
		if (err != nil) != tc.fail {
			t.Fatalf("%v: %v", tc.args, err)
		}
	}
	if puts != 1 {
		t.Fatal(puts)
	}
}
