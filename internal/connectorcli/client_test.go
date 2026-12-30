package connectorcli

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const dingTalkCLIDeniedMessage = "device authorization failed: 您暂无 CLI 数据访问权限，请联系管理员开启"

func TestAuthorizationURLAndErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		value   string
		allowed bool
	}{{"https://open.feishu.cn/device?token=test", true}, {"https://accounts.larksuite.com/device", true}, {"https://feishu.cn.attacker.example/device", false}, {"https://user@open.feishu.cn/device", false}, {"http://open.feishu.cn/device", false}, {"https://open.feishu.cn:8443/device", false}} {
		if got := AllowedAuthorizationURL(tc.value, []string{"feishu.cn", "larksuite.com"}); got != tc.allowed {
			t.Errorf("%q allowed=%v", tc.value, got)
		}
	}
	var result *OperationError
	if err := OperationFailure([]byte(`{"error":"access_denied","access_token":"secret"}`)); !errors.As(err, &result) || result.Code != "authorization_denied" || strings.Contains(err.Error(), "secret") {
		t.Fatalf("error=%v", err)
	}
	if err := OperationFailure([]byte("Step 4: 检查组织 CLI 授权状态...\n" + `{"error":{"actions":["dws doctor --json"],"category":"auth","code":2,"message":"device authorization failed: 您暂无 CLI 数据访问权限，请联系管理员开启"}}`)); !errors.As(err, &result) || result.Code != "cli_command_failed" || result.Message != dingTalkCLIDeniedMessage || strings.Contains(err.Error(), "管理员") {
		t.Fatalf("structured cli error=%v", err)
	}
	if err := OperationFailure([]byte(`{"error":{"message":"device authorization failed: \u60a8\u6682\u65e0 CLI \u6570\u636e\u8bbf\u95ee\u6743\u9650\uff0c\u8bf7\u8054\u7cfb\u7ba1\u7406\u5458\u5f00\u542f"}}`)); !errors.As(err, &result) || result.Code != "cli_command_failed" || result.Message != dingTalkCLIDeniedMessage {
		t.Fatalf("escaped structured error=%v", err)
	}
	if err := OperationFailure([]byte(`{"error":{"message":"line one\n\tline\u0000two"}}`)); !errors.As(err, &result) || result.Code != "cli_operation_failed" || result.Message != "" {
		t.Fatalf("untrusted structured error=%+v", result)
	}
	if err := OperationFailure([]byte(`{"error":{"message":"` + dingTalkCLIDeniedMessage + `","detail":"permission denied"}}`)); !errors.As(err, &result) || result.Code != "permission_denied" || result.Message != "" {
		t.Fatalf("known code precedence result=%+v", result)
	}
	if err := OperationFailure([]byte("plain failure")); !errors.As(err, &result) || result.Code != "cli_operation_failed" || result.Message != "" {
		t.Fatalf("fallback error=%v", err)
	}
}

func TestOperationFailureReadsTrustedStructuredMessageWithSurroundingOutput(t *testing.T) {
	trustedJSON := `{"error":{"message":"` + dingTalkCLIDeniedMessage + `"}}`
	for _, tc := range []struct {
		name    string
		output  string
		message string
	}{
		{"trailing warning", trustedJSON + "\nwarning: retry later", dingTalkCLIDeniedMessage},
		{"surrounding objects", "warming cache\n{\"event\":\"start\"}\n" + trustedJSON + "\n{\"event\":\"done\"}", dingTalkCLIDeniedMessage},
		{"untrusted before trusted", `{"error":{"message":"Authorization header: abc123xyz"}}` + "\n" + trustedJSON, dingTalkCLIDeniedMessage},
		{"malformed prefix", "{not json}\n" + `{"error":{"message":"` + dingTalkCLIDeniedMessage + `"}}`, dingTalkCLIDeniedMessage},
		{"nested object and trailing text", `{"meta":{"id":1},"error":{"message":"` + dingTalkCLIDeniedMessage + `"}} trailing`, dingTalkCLIDeniedMessage},
		{"non-string message", `{"error":{"message":123}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result *OperationError
			err := OperationFailure([]byte(tc.output))
			if !errors.As(err, &result) {
				t.Fatalf("error=%v", err)
			}
			if tc.message == "" {
				if result.Code != "cli_operation_failed" || result.Message != "" {
					t.Fatalf("fallback result=%+v", result)
				}
				return
			}
			if result.Code != "cli_command_failed" || result.Message != tc.message {
				t.Fatalf("result=%+v, want message %q", result, tc.message)
			}
		})
	}
}

func TestOperationFailureFailsClosedForUntrustedMessages(t *testing.T) {
	for _, message := range []string{
		"Authorization header: abc123xyz",
		"key: abc123xyz",
		"pin: 123456",
		"otp: 123456",
		"Auth: abc123xyz",
		"header: abc123xyz",
		"private_key: abc123xyz",
		"access_key: abc123xyz",
		"basic abcdefghij",
		"device authorization failed: 您暂无 CLI 数据访问权限，请联系管理员开启; Authorization header: abc123xyz",
		"device authorization failed for https://alice:pass@login.example.com/device?device_code=URLCODE123&token=querysecret",
		"quota exceeded",
		strings.Repeat("a", 400),
	} {
		output := `{"error":{"message":"` + message + `"}}`
		var result *OperationError
		err := OperationFailure([]byte(output))
		if !errors.As(err, &result) || result.Code != "cli_operation_failed" || result.Message != "" {
			t.Fatalf("untrusted message was exposed: message=%q result=%+v err=%v", message, result, err)
		}
	}
}

func TestOperationFailureBoundsStructuredMessageScan(t *testing.T) {
	output := []byte(strings.Repeat(`{"a":`, 20000))
	start := time.Now()
	err := OperationFailure(output)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("malformed output scan took %s", elapsed)
	}
	var result *OperationError
	if !errors.As(err, &result) || result.Code != "cli_operation_failed" || result.Message != "" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestOperationFailureDropsPlaceholderOnlyMessage(t *testing.T) {
	var result *OperationError
	err := OperationFailure([]byte(`{"error":{"message":"https://user:secret@example.com/device?code=abc"}}`))
	if !errors.As(err, &result) || result.Code != "cli_operation_failed" || result.Message != "" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestTrustedCLIMessageAllowsOnlyReviewedExactMessages(t *testing.T) {
	for message := range trustedCLIErrorMessages {
		if message == "" || len([]rune(message)) > maxTrustedCLIMessageRunes || trustedCLIMessage(message) != message {
			t.Fatalf("invalid trusted CLI message %q", message)
		}
	}
	for _, tc := range []struct{ input, want string }{
		{dingTalkCLIDeniedMessage, dingTalkCLIDeniedMessage},
		{"device authorization failed:\n\t您暂无 CLI 数据访问权限，请联系管理员开启", dingTalkCLIDeniedMessage},
		{"Authorization header: abc123xyz", ""},
		{"token abcdef", ""},
		{"device code returned abcdef", ""},
		{"device code expired", ""},
		{"token is required", ""},
		{"basic validation failed", ""},
		{"basic dXNlcjpwYXNz", ""},
		{"code=abcdef", ""},
		{"device authorization failed: 您暂无 CLI 数据访问权限", ""},
	} {
		if got := trustedCLIMessage(tc.input); got != tc.want {
			t.Errorf("trustedCLIMessage(%q)=%q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestCommandOutputPublishesEachURLOnce(t *testing.T) {
	var urls []string
	w := &commandOutput{domains: []string{"example.com"}, notify: func(value string) { urls = append(urls, value) }}
	for _, chunk := range []string{"Open https://example.com/authorize?code=first\n", "Polling https://example.com/poll\n", "Still waiting\n"} {
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if len(urls) != 2 || urls[0] != "https://example.com/authorize?code=first" || urls[1] != "https://example.com/poll" {
		t.Fatalf("repeated or changed URLs: %v", urls)
	}
}

func TestGitHubDeviceCodeOutput(t *testing.T) {
	var codes []string
	w := commandOutput{githubUserCode: func(code string) { codes = append(codes, code) }}
	for _, chunk := range []string{"unrelated: ABCD-1234\n! First copy your one-time code: WXYZ-", "3456\r\nOpen this URL to continue in your web browser: https://github.com/login/device\n", "other output"} {
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if len(codes) != 1 || codes[0] != "WXYZ-3456" {
		t.Fatal("device code was not parsed once")
	}
}
