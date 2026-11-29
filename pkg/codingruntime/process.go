package codingruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/creack/pty"
	agentsdk "github.com/domainry/domainry-agent-sdk"
)

func (r *Runtime) terminalOpen(ctx context.Context, key string, raw json.RawMessage) agentsdk.ConversationToolResult {
	var in struct{ Columns, Rows uint16 }
	if json.Unmarshal(raw, &in) != nil {
		return failed("coding_input_invalid")
	}
	if in.Columns == 0 {
		in.Columns = 120
	}
	if in.Rows == 0 {
		in.Rows = 30
	}
	cmd, err := r.sandboxCommand(context.WithoutCancel(ctx), "", []string{r.shell})
	if err != nil {
		return failed("coding_terminal_unavailable")
	}
	r.mu.Lock()
	state := r.scopes[key]
	if state != nil && len(state.terminals) >= 8 {
		r.mu.Unlock()
		return failed("coding_terminal_limit")
	}
	r.mu.Unlock()
	file, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: in.Columns, Rows: in.Rows})
	if err != nil {
		return failed("coding_terminal_unavailable")
	}
	id := resourceID("term", key, "")
	p := &processState{id: id, cmd: cmd, in: file, out: &boundedBuffer{}, done: make(chan struct{})}
	r.mu.Lock()
	state = r.scopes[key]
	if state == nil {
		state = &scopeState{terminals: map[string]*processState{}, processes: map[string]*processState{}}
		r.scopes[key] = state
	}
	state.terminals[id] = p
	r.mu.Unlock()
	go p.capture(file)
	return completed(map[string]any{"kind": "terminal", "terminal_id": id, "status": "running", "cursor": 0, "columns": in.Columns, "rows": in.Rows})
}

func (p *processState) capture(reader io.ReadCloser) {
	_, _ = io.Copy(p.out, reader)
	_ = reader.Close()
	err := p.cmd.Wait()
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		} else {
			code = -1
		}
	}
	p.mu.Lock()
	p.exitCode = &code
	p.mu.Unlock()
	close(p.done)
}

func (r *Runtime) terminalSend(key string, raw json.RawMessage) agentsdk.ConversationToolResult {
	var in struct {
		ID    string `json:"terminal_id"`
		Input string `json:"input"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return failed("coding_input_invalid")
	}
	p := r.lookup(key, in.ID, true)
	if p == nil {
		return failed("coding_terminal_unavailable")
	}
	select {
	case <-p.done:
		return failed("coding_terminal_closed")
	default:
	}
	if _, err := io.WriteString(p.in, in.Input); err != nil {
		return failed("coding_terminal_write_failed")
	}
	return completed(map[string]any{"kind": "terminal_input", "terminal_id": in.ID, "bytes": len(in.Input)})
}

func (r *Runtime) processRun(ctx context.Context, raw json.RawMessage) agentsdk.ConversationToolResult {
	var in struct {
		Argv           []string `json:"argv"`
		Directory      string   `json:"working_directory"`
		TimeoutMillis  int      `json:"timeout_ms"`
		MaxOutputBytes int      `json:"max_output_bytes"`
	}
	if json.Unmarshal(raw, &in) != nil || len(in.Argv) == 0 {
		return failed("coding_input_invalid")
	}
	if in.TimeoutMillis == 0 {
		in.TimeoutMillis = 120_000
	}
	if in.MaxOutputBytes == 0 {
		in.MaxOutputBytes = 32_768
	}
	if in.TimeoutMillis < 1 || in.TimeoutMillis > 300_000 || in.MaxOutputBytes < 1 || in.MaxOutputBytes > 65_536 {
		return failed("coding_input_invalid")
	}
	executionCtx, cancel := context.WithTimeout(ctx, time.Duration(in.TimeoutMillis)*time.Millisecond)
	defer cancel()
	cmd, err := r.sandboxCommand(executionCtx, in.Directory, in.Argv)
	if err != nil {
		return failed("coding_process_unavailable")
	}
	configureProcessGroup(cmd)
	output := &boundedBuffer{}
	cmd.Stdout, cmd.Stderr = output, output
	started := time.Now()
	if err = cmd.Start(); err != nil {
		return failed("coding_process_unavailable")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	interrupted := false
	select {
	case err = <-done:
	case <-executionCtx.Done():
		interrupted = true
		if cmd.Process != nil {
			_ = terminateProcessGroup(cmd.Process, false)
		}
		select {
		case err = <-done:
		case <-time.After(500 * time.Millisecond):
			if cmd.Process != nil {
				_ = terminateProcessGroup(cmd.Process, true)
			}
			select {
			case err = <-done:
			case <-time.After(2 * time.Second):
				err = executionCtx.Err()
			}
		}
	}
	text, truncated, dropped := output.tail(in.MaxOutputBytes)
	exitCode := 0
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			exitCode = exit.ExitCode()
		} else {
			exitCode = -1
		}
	}
	payload := map[string]any{
		"kind": "process_result", "status": "exited", "output": text, "exit_code": exitCode,
		"duration_ms": time.Since(started).Milliseconds(), "truncated": truncated, "dropped_bytes": dropped,
	}
	if interrupted {
		code := "coding_process_cancelled"
		payload["status"] = "cancelled"
		if errors.Is(executionCtx.Err(), context.DeadlineExceeded) {
			code = "coding_process_timeout"
			payload["status"] = "timed_out"
		}
		payload["error"] = code
		encoded, _ := json.Marshal(payload)
		return agentsdk.ConversationToolResult{Status: "uncertain", ErrorCode: code, Content: encoded}
	}
	return completed(payload)
}

func (r *Runtime) processStart(ctx context.Context, key string, raw json.RawMessage) agentsdk.ConversationToolResult {
	var in struct {
		Argv      []string `json:"argv"`
		Directory string   `json:"working_directory"`
	}
	if json.Unmarshal(raw, &in) != nil || len(in.Argv) == 0 {
		return failed("coding_input_invalid")
	}
	cmd, err := r.sandboxCommand(context.WithoutCancel(ctx), in.Directory, in.Argv)
	if err != nil {
		return failed("coding_process_unavailable")
	}
	r.mu.Lock()
	state := r.scopes[key]
	if state != nil && len(state.processes) >= 32 {
		r.mu.Unlock()
		return failed("coding_process_limit")
	}
	r.mu.Unlock()
	configureProcessGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return failed("coding_process_unavailable")
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return failed("coding_process_unavailable")
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return failed("coding_process_unavailable")
	}
	if err = cmd.Start(); err != nil {
		return failed("coding_process_unavailable")
	}
	id := resourceID("proc", key, "")
	p := &processState{id: id, cmd: cmd, in: stdin, out: &boundedBuffer{}, done: make(chan struct{})}
	r.mu.Lock()
	state = r.scopes[key]
	if state == nil {
		state = &scopeState{terminals: map[string]*processState{}, processes: map[string]*processState{}}
		r.scopes[key] = state
	}
	state.processes[id] = p
	r.mu.Unlock()
	go func() {
		var wait sync.WaitGroup
		wait.Add(2)
		go func() { defer wait.Done(); _, _ = io.Copy(p.out, stdout) }()
		go func() { defer wait.Done(); _, _ = io.Copy(p.out, stderr) }()
		err := cmd.Wait()
		wait.Wait()
		code := 0
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				code = exit.ExitCode()
			} else {
				code = -1
			}
		}
		p.mu.Lock()
		p.exitCode = &code
		p.mu.Unlock()
		close(p.done)
	}()
	return completed(map[string]any{"kind": "process", "process_id": id, "status": "running", "cursor": 0, "argv": in.Argv, "working_directory": in.Directory})
}

func (r *Runtime) lookup(key, id string, terminal bool) *processState {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.scopes[key]
	if state == nil {
		return nil
	}
	if terminal {
		return state.terminals[id]
	}
	return state.processes[id]
}

func (r *Runtime) processRead(key string, raw json.RawMessage, terminal bool) agentsdk.ConversationToolResult {
	var in struct {
		TerminalID string `json:"terminal_id"`
		ProcessID  string `json:"process_id"`
		Cursor     int64  `json:"cursor"`
		MaxBytes   int    `json:"max_bytes"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return failed("coding_input_invalid")
	}
	if in.MaxBytes == 0 {
		in.MaxBytes = 32768
	}
	id := in.ProcessID
	if terminal {
		id = in.TerminalID
	}
	p := r.lookup(key, id, terminal)
	if p == nil {
		return failed(map[bool]string{true: "coding_terminal_unavailable", false: "coding_process_unavailable"}[terminal])
	}
	output, next, more, err := p.out.read(in.Cursor, in.MaxBytes)
	if err != nil {
		return failed(err.Error())
	}
	status := "running"
	var exitCode *int
	p.mu.Lock()
	if p.exitCode != nil {
		status = "exited"
		value := *p.exitCode
		exitCode = &value
	}
	p.mu.Unlock()
	kind := "process_output"
	idKey := "process_id"
	if terminal {
		kind = "terminal_output"
		idKey = "terminal_id"
	}
	return completed(map[string]any{"kind": kind, idKey: id, "status": status, "output": output, "cursor": in.Cursor, "next_cursor": next, "more": more, "exit_code": exitCode})
}

func (r *Runtime) processStop(key string, raw json.RawMessage, terminal bool) agentsdk.ConversationToolResult {
	var in struct {
		TerminalID string `json:"terminal_id"`
		ProcessID  string `json:"process_id"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return failed("coding_input_invalid")
	}
	id := in.ProcessID
	if terminal {
		id = in.TerminalID
	}
	p := r.lookup(key, id, terminal)
	if p == nil {
		return failed(map[bool]string{true: "coding_terminal_unavailable", false: "coding_process_unavailable"}[terminal])
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = terminateProcessGroup(p.cmd.Process, false)
	}
	return completed(map[string]any{"kind": map[bool]string{true: "terminal", false: "process"}[terminal], map[bool]string{true: "terminal_id", false: "process_id"}[terminal]: id, "status": "stopping"})
}
