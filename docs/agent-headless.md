# Agent headless coding host

`cmd/domainry-agent-headless` is the Runtime-owned host for one isolated coding
benchmark task. Agent owns the model loop, SQLite execution state,
authorization, exact write-confirmation receipts and trace projection through
`module.RunHeadless`. Runtime owns filesystem, terminal, process and LSP
execution through `pkg/codingruntime`; the command does not duplicate either
side.

The command is designed for an existing task container or VM. It selects
`outer_sandbox` explicitly and therefore requires
`DOMAINRY_AGENT_OUTER_SANDBOX=1`. This value is an orchestration attestation,
not a way to create isolation: the caller must already constrain filesystem,
process and network access for the whole command. Without the explicit value,
the command fails before reading the prompt or opening the workspace. Ordinary
Runtime composition keeps the fail-closed default, which uses macOS
`sandbox-exec` and rejects unsupported operating systems.

The model credential is accepted only through
`DOMAINRY_AGENT_MODEL_API_KEY`. The prompt is accepted only through
`--prompt-file`; neither value is placed in argv, the result envelope or error
text. Model routing metadata, session identity and all budgets are explicit
flags. The command emits exactly one `domainry_headless_result` JSON envelope
and exits nonzero for configuration, runtime, model or Agent failure.

Example inside an already isolated task container:

```bash
DOMAINRY_AGENT_OUTER_SANDBOX=1 \
DOMAINRY_AGENT_MODEL_API_KEY='<managed secret>' \
domainry-agent-headless \
  --prompt-file /scripts/task.txt \
  --workdir /workspace \
  --session-id benchmark-case-001 \
  --model claude-sonnet-5 \
  --provider gateway \
  --protocol messages \
  --base-url https://model-gateway.example \
  --reasoning-effort high \
  --timeout 30m
```

The default task budget is 128 model steps, 64 tool calls, a 256 KiB prompt,
64 KiB model text and 256 KiB tool arguments. Those values are versioned by
the Agent headless profile and may be lowered explicitly by the evaluator.
