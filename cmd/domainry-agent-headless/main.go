// Command domainry-agent-headless runs one repository task through Domainry's
// production Agent loop inside a deployment-owned task sandbox.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	agentmodule "github.com/domainry/domainry-agent/module"
	"github.com/domainry/domainry-runtime/pkg/codingruntime"
)

const (
	resultSchema            = "domainry_headless_result"
	resultVersion           = 1
	modelAPIKeyEnvironment  = "DOMAINRY_AGENT_MODEL_API_KEY"
	outerSandboxEnvironment = "DOMAINRY_AGENT_OUTER_SANDBOX"
)

type config struct {
	chatMaxOutputTokensField                                                                                string
	promptFile, workdir, sessionID, model, provider, protocol, baseURL, reasoningEffort                     string
	timeout                                                                                                 time.Duration
	contextTokens, maxOutputTokens, maxSteps, maxToolCalls, maxInputBytes, maxOutputBytes, maxArgumentBytes int
}

type resultEnvelope struct {
	Schema         string                    `json:"schema"`
	Version        int                       `json:"version"`
	Status         string                    `json:"status"`
	ErrorCode      string                    `json:"error_code,omitempty"`
	ProfileVersion string                    `json:"profile_version,omitempty"`
	Output         string                    `json:"output,omitempty"`
	Run            *agentsdk.ConversationRun `json:"run,omitempty"`
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	cfg, code := parseConfig(args, stderr)
	if code != "" {
		return writeFailure(stdout, code)
	}
	credential := strings.TrimSpace(getenv(modelAPIKeyEnvironment))
	if credential == "" {
		return writeFailure(stdout, "model_credential_missing")
	}
	if strings.TrimSpace(getenv(outerSandboxEnvironment)) != "1" {
		return writeFailure(stdout, "outer_sandbox_not_attested")
	}
	prompt, err := readBounded(cfg.promptFile, cfg.maxInputBytes)
	if err != nil {
		return writeFailure(stdout, "prompt_unavailable")
	}
	coding, err := codingruntime.New(codingruntime.Options{
		WorkspaceRoot: cfg.workdir, Shell: "/bin/sh", IsolationMode: codingruntime.IsolationModeOuterSandbox,
	})
	if err != nil {
		return writeFailure(stdout, "coding_runtime_unavailable")
	}
	defer coding.Close()

	client := &http.Client{Timeout: min(2*time.Minute, cfg.timeout), Transport: &sessionHeaders{
		base: http.DefaultTransport, sessionID: cfg.sessionID,
	}}
	modelURL, err := conversationModelURL(cfg.baseURL, cfg.protocol)
	if err != nil {
		return writeFailure(stdout, "model_configuration_invalid")
	}
	efforts := []string{}
	if cfg.reasoningEffort != "" {
		efforts = append(efforts, cfg.reasoningEffort)
	}
	model, err := agentmodule.NewConversationModel(agentmodule.ConversationModelConfig{
		Provider: cfg.provider, Protocol: cfg.protocol, URL: modelURL, APIKey: credential, Model: cfg.model,
		ChatMaxOutputTokensField: cfg.chatMaxOutputTokensField, ContextTokenLimit: cfg.contextTokens, MaxOutputTokens: cfg.maxOutputTokens,
		StructuredOutput: true, ReasoningEfforts: efforts, DefaultReasoningEffort: cfg.reasoningEffort, Client: client,
	})
	if err != nil {
		return writeFailure(stdout, "model_configuration_invalid")
	}
	runCtx, cancel := context.WithTimeout(ctx, cfg.timeout+30*time.Second)
	defer cancel()
	result, err := agentmodule.RunHeadless(runCtx, agentmodule.HeadlessRequest{
		SessionID: cfg.sessionID, Prompt: string(prompt), Model: model, CodingRuntime: coding,
		Timeout: cfg.timeout, MaxSteps: cfg.maxSteps, MaxToolCalls: cfg.maxToolCalls,
		MaxInputBytes: cfg.maxInputBytes, MaxOutputBytes: cfg.maxOutputBytes, MaxArgumentBytes: cfg.maxArgumentBytes,
	})
	if err != nil {
		return writeFailure(stdout, "agent_execution_failed")
	}
	envelope := resultEnvelope{
		Schema: resultSchema, Version: resultVersion, Status: result.Run.Status,
		ProfileVersion: result.ProfileVersion, Output: result.Output, Run: &result.Run,
	}
	if result.Run.Status != "completed" {
		envelope.ErrorCode = result.Run.ErrorCode
		if envelope.ErrorCode == "" {
			envelope.ErrorCode = "agent_not_completed"
		}
	}
	if json.NewEncoder(stdout).Encode(envelope) != nil {
		return 1
	}
	if result.Run.Status != "completed" {
		return 1
	}
	return 0
}

func conversationModelURL(baseURL, protocol string) (string, error) {
	routes := map[string]string{
		"responses":        "/responses",
		"messages":         "/messages",
		"chat_completions": "/chat/completions",
	}
	route, ok := routes[protocol]
	if !ok {
		return "", fmt.Errorf("unsupported model protocol")
	}
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawPath != "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", fmt.Errorf("invalid model endpoint base URL")
	}
	basePath := strings.TrimRight(parsed.Path, "/")
	if basePath == "" {
		basePath = "/v1"
	}
	parsed.Path = basePath + route
	return parsed.String(), nil
}

func parseConfig(args []string, stderr io.Writer) (config, string) {
	var cfg config
	flags := flag.NewFlagSet("domainry-agent-headless", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&cfg.promptFile, "prompt-file", "", "path to the task prompt")
	flags.StringVar(&cfg.workdir, "workdir", "", "isolated repository workspace")
	flags.StringVar(&cfg.sessionID, "session-id", "", "platform session identity")
	flags.StringVar(&cfg.model, "model", "", "model catalog identity")
	flags.StringVar(&cfg.provider, "provider", "gateway", "gateway or compatible")
	flags.StringVar(&cfg.protocol, "protocol", "responses", "responses, messages, or chat_completions")
	flags.StringVar(&cfg.baseURL, "base-url", "", "model service origin")
	flags.StringVar(&cfg.chatMaxOutputTokensField, "chat-max-output-tokens-field", "", "chat gateway token field: max_tokens or max_completion_tokens")
	flags.StringVar(&cfg.reasoningEffort, "reasoning-effort", "", "frozen reasoning effort")
	flags.DurationVar(&cfg.timeout, "timeout", 30*time.Minute, "task timeout")
	flags.IntVar(&cfg.contextTokens, "context-tokens", 200_000, "model context limit")
	flags.IntVar(&cfg.maxOutputTokens, "max-output-tokens", 32_000, "per-call output token limit")
	flags.IntVar(&cfg.maxSteps, "max-steps", 128, "Agent model-step budget")
	flags.IntVar(&cfg.maxToolCalls, "max-tool-calls", 64, "Agent tool-call budget")
	flags.IntVar(&cfg.maxInputBytes, "max-input-bytes", 256*1024, "prompt byte limit")
	flags.IntVar(&cfg.maxOutputBytes, "max-output-bytes", 64*1024, "model text byte limit")
	flags.IntVar(&cfg.maxArgumentBytes, "max-argument-bytes", 256*1024, "tool argument byte limit")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return cfg, "arguments_invalid"
	}
	cfg.promptFile, cfg.workdir, cfg.sessionID, cfg.model = strings.TrimSpace(cfg.promptFile), strings.TrimSpace(cfg.workdir), strings.TrimSpace(cfg.sessionID), strings.TrimSpace(cfg.model)
	cfg.provider, cfg.protocol, cfg.baseURL, cfg.reasoningEffort = strings.TrimSpace(cfg.provider), strings.TrimSpace(cfg.protocol), strings.TrimRight(strings.TrimSpace(cfg.baseURL), "/"), strings.TrimSpace(cfg.reasoningEffort)
	validProvider := cfg.provider == "gateway" || cfg.provider == "compatible"
	validProtocol := cfg.protocol == "responses" || cfg.protocol == "messages" || cfg.protocol == "chat_completions"
	if cfg.promptFile == "" || cfg.workdir == "" || cfg.sessionID == "" || len(cfg.sessionID) > 4096 || cfg.model == "" || cfg.baseURL == "" || !validProvider || !validProtocol {
		return cfg, "arguments_invalid"
	}
	if cfg.timeout < time.Second || cfg.timeout > 2*time.Hour || cfg.contextTokens < 1 || cfg.contextTokens > 100_000_000 || cfg.maxOutputTokens < 1 ||
		cfg.maxSteps < 1 || cfg.maxSteps > 256 || cfg.maxToolCalls < 1 || cfg.maxToolCalls > 64 || cfg.maxInputBytes < 1 || cfg.maxInputBytes > 1024*1024 ||
		cfg.maxOutputBytes < 1 || cfg.maxOutputBytes > 1024*1024 || cfg.maxArgumentBytes < 1 || cfg.maxArgumentBytes > 1024*1024 {
		return cfg, "budget_invalid"
	}
	return cfg, ""
}

func readBounded(path string, limit int) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(content) == 0 || len(content) > limit {
		return nil, fmt.Errorf("prompt exceeds %s bytes", strconv.Itoa(limit))
	}
	return content, nil
}

func writeFailure(stdout io.Writer, code string) int {
	_ = json.NewEncoder(stdout).Encode(resultEnvelope{Schema: resultSchema, Version: resultVersion, Status: "failed", ErrorCode: code})
	return 1
}

type sessionHeaders struct {
	base      http.RoundTripper
	sessionID string
}

func (transport *sessionHeaders) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	clone.Header = request.Header.Clone()
	clone.Header.Set("X-Session-Id", transport.sessionID)
	clone.Header.Set("X-Conversation-Id", transport.sessionID)
	clone.Header.Set("X-Channel", "internal_proxy_usage")
	clone.Header.Set("X-Client-Name", "domainry-agent")
	return transport.base.RoundTrip(clone)
}
