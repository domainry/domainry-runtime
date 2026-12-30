package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHeadlessWriteChild(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" || os.Args[len(os.Args)-1] != "write-main" {
		return
	}
	f, err := os.OpenFile("main.go", os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("package main\n"); err != nil {
		t.Fatal(err)
	}
}

func TestRunExecutesHeadlessAgentAndPreservesPlatformSession(t *testing.T) {
	arguments := `{"argv":["/bin/sh","-c","printf 'package main\\n' > main.go"]}`
	if runtime.GOOS == "windows" {
		// Execute this test binary as a child so that the model's tool call
		// writes exact LF bytes without depending on a PowerShell installation.
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string][]string{"argv": {exe, "-test.run=^TestHeadlessWriteChild$", "--", "write-main"}})
		if err != nil {
			t.Fatal(err)
		}
		arguments = string(raw)
	}
	const credential = "headless-test-secret"
	const sessionID = "platform-session-001"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.URL.Path != "/openai/v1/chat/completions" {
			t.Errorf("unexpected model route: %s", request.URL.Path)
		}
		if request.Header.Get("X-Api-Key") != credential || request.Header.Get("X-Session-Id") != sessionID || request.Header.Get("X-Conversation-Id") != sessionID || request.Header.Get("X-Channel") != "internal_proxy_usage" || request.Header.Get("X-Client-Name") != "domainry-agent" {
			t.Errorf("platform routing headers are incomplete: %+v", request.Header)
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		if requests.Load() == 1 {
			writeSSE(writer,
				map[string]any{"model": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "write-main", "type": "function", "function": map[string]any{"name": "coding_process_run", "arguments": arguments}}}}, "finish_reason": ""}}},
				map[string]any{"model": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}},
				map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}},
			)
			return
		}
		writeSSE(writer,
			map[string]any{"model": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": "implemented"}, "finish_reason": ""}}},
			map[string]any{"model": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}},
			map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 8, "completion_tokens": 2}},
		)
	}))
	defer server.Close()
	workspace := t.TempDir()
	prompt := filepath.Join(t.TempDir(), "prompt.txt")
	if err := os.WriteFile(prompt, []byte("Create main.go."), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"--prompt-file", prompt, "--workdir", workspace, "--session-id", sessionID,
		"--model", "fixture", "--protocol", "chat_completions", "--chat-max-output-tokens-field", "max_tokens", "--base-url", server.URL + "/openai/v1/",
		"--timeout", "10s", "--max-output-tokens", "4096",
	}, &stdout, &stderr, func(name string) string {
		if name == modelAPIKeyEnvironment {
			return credential
		}
		if name == outerSandboxEnvironment {
			return "1"
		}
		return ""
	})
	if code != 0 {
		t.Fatalf("headless command failed: stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
	var envelope resultEnvelope
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Schema != resultSchema || envelope.Version != resultVersion || envelope.Status != "completed" || envelope.ProfileVersion != "domainry-coding-v2" || envelope.Output != "implemented" || envelope.Run == nil {
		t.Fatalf("unexpected result envelope: %+v", envelope)
	}
	if envelope.Run.Metrics.ModelCalls != 2 || envelope.Run.Metrics.ToolCalls != 1 || envelope.Run.Metrics.ConfirmationDecisions != 1 || requests.Load() != 2 {
		t.Fatalf("execution evidence is incomplete: requests=%d run=%+v", requests.Load(), envelope.Run)
	}
	content, err := os.ReadFile(filepath.Join(workspace, "main.go"))
	if err != nil || string(content) != "package main\n" {
		t.Fatalf("coding effect is missing: content=%q err=%v", content, err)
	}
	if strings.Contains(stdout.String(), credential) || strings.Contains(stderr.String(), credential) {
		t.Fatal("model credential reached command output")
	}
}

func TestConversationModelURL(t *testing.T) {
	tests := []struct {
		base, protocol, expected string
		valid                    bool
	}{
		{"https://models.example.test", "responses", "https://models.example.test/v1/responses", true},
		{"https://models.example.test/v1/", "messages", "https://models.example.test/v1/messages", true},
		{"http://gateway.internal/openai/v1", "chat_completions", "http://gateway.internal/openai/v1/chat/completions", true},
		{"https://user:secret@models.example.test/v1", "responses", "", false},
		{"https://models.example.test/v1?secret=value", "responses", "", false},
		{"https://models.example.test/v1#fragment", "responses", "", false},
		{"https://models.example.test/v1", "unknown", "", false},
	}
	for _, test := range tests {
		actual, err := conversationModelURL(test.base, test.protocol)
		if test.valid && (err != nil || actual != test.expected) {
			t.Errorf("conversationModelURL(%q, %q) = %q, %v; want %q", test.base, test.protocol, actual, err, test.expected)
		}
		if !test.valid && err == nil {
			t.Errorf("conversationModelURL(%q, %q) unexpectedly accepted %q", test.base, test.protocol, actual)
		}
	}
}

func TestRunReturnsSanitizedConfigurationFailure(t *testing.T) {
	const credential = "configuration-secret"
	prompt := filepath.Join(t.TempDir(), "prompt.txt")
	if err := os.WriteFile(prompt, []byte("task"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{
		"--prompt-file", prompt, "--workdir", t.TempDir(), "--session-id", "session",
		"--model", "fixture", "--base-url", "://invalid",
	}, &stdout, &stderr, func(name string) string {
		if name == outerSandboxEnvironment {
			return "1"
		}
		return credential
	})
	if code == 0 || !strings.Contains(stdout.String(), "model_configuration_invalid") {
		t.Fatalf("configuration failure was not classified: code=%d output=%s", code, stdout.String())
	}
	if strings.Contains(stdout.String(), credential) || strings.Contains(stderr.String(), credential) {
		t.Fatal("model credential reached failure output")
	}
}

func writeSSE(writer http.ResponseWriter, frames ...map[string]any) {
	for _, frame := range frames {
		raw, _ := json.Marshal(frame)
		fmt.Fprintf(writer, "data: %s\n\n", raw)
	}
	fmt.Fprint(writer, "data: [DONE]\n\n")
}
