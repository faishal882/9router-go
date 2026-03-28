# QUICKSTART

## 1. Build

```bash
cd ../9router-go
go mod tidy
go build -o routerd ./cmd/routerd
```

## 2. Log in

```bash
./routerd login codex
./routerd login gemini
./routerd login antigravity
```

## 3. Configure Claude Code

```bash
./routerd claude-install
```

## 4. Run

```bash
./routerd serve
```

Health check:

```bash
curl http://127.0.0.1:4317/healthz
```

## 5. Run in background on Linux

```bash
./routerd install-systemd
systemctl --user status routerd
```

## Default model prefixes

- `cx/...` -> Codex
- `gc/...` -> Gemini
- `ag/...` -> Antigravity

Examples:

- `cx/gpt-5.2-codex`
- `gc/gemini-2.5-pro`
- `ag/claude-sonnet-4-6`

## Important files

- SQLite DB: `~/.9router-go/state.db`
- Claude settings: `~/.claude/settings.json`

For full documentation, see [README.md](./README.md).
