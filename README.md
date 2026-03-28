# 9router-go

`9router-go` is a small, always-on local Go daemon that makes **Claude Code** talk to **Codex**, **Gemini**, and **Antigravity** through a Claude-compatible HTTP interface.

It is a reduced-scope, low-memory rewrite of the original `9router` idea.

---

## Summary

### What it does

`9router-go` sits between Claude Code and upstream model providers.

Claude Code thinks it is talking to a normal Anthropic-compatible endpoint:

- `POST /v1/messages`
- `POST /v1/messages/count_tokens`
- `GET /v1/models`

But the daemon actually:

1. receives Claude-style requests from Claude Code
2. chooses an upstream provider from the model prefix
3. translates the request into that provider's native shape
4. sends it to the upstream provider using your OAuth login
5. translates the upstream response back into a Claude-compatible response
6. returns it to Claude Code

### Supported client

- **Claude Code**

### Supported upstream providers

- **Codex** via `cx/...`
- **Gemini** via `gc/...`
- **Antigravity** via `ag/...`

### Main goal

Run a simple background daemon with low memory usage so Claude Code can use non-Anthropic providers locally.

### Typical setup in one sentence

You log in once with OAuth, point Claude Code at `http://127.0.0.1:4317`, and then select models like `cx/gpt-5.4-mini` or `gc/gemini-2.5-pro` inside Claude Code.

---

## Table of contents

- [Summary](#summary)
- [What this project is and is not](#what-this-project-is-and-is-not)
- [How routing works](#how-routing-works)
- [Supported model prefixes](#supported-model-prefixes)
- [Current implementation status](#current-implementation-status)
- [Requirements](#requirements)
- [Install and first run](#install-and-first-run)
- [Detailed setup guide](#detailed-setup-guide)
  - [1. Build the binary](#1-build-the-binary)
  - [2. Log in to providers](#2-log-in-to-providers)
  - [3. Configure Claude Code](#3-configure-claude-code)
  - [4. Start the daemon](#4-start-the-daemon)
  - [5. Verify the daemon](#5-verify-the-daemon)
  - [6. Run it in the background](#6-run-it-in-the-background)
- [How Claude Code is configured](#how-claude-code-is-configured)
- [How OAuth works](#how-oauth-works)
- [How requests are translated](#how-requests-are-translated)
- [Commands](#commands)
- [Configuration reference](#configuration-reference)
- [API reference](#api-reference)
- [Storage and files](#storage-and-files)
- [Provider notes](#provider-notes)
  - [Codex notes](#codex-notes)
  - [Gemini notes](#gemini-notes)
  - [Antigravity notes](#antigravity-notes)
- [Claude Code behavior notes](#claude-code-behavior-notes)
- [Token and `max_tokens` notes](#token-and-max_tokens-notes)
- [Troubleshooting](#troubleshooting)
- [Security notes](#security-notes)
- [Development notes](#development-notes)
- [Known limitations](#known-limitations)

---

## What this project is and is not

## What it is

This project is:

- a **single local binary**
- a **small Go daemon**
- focused on **Claude Code only** as the client
- focused on only **three upstreams**:
  - Codex
  - Gemini
  - Antigravity
- designed to run as a **background service**
- designed to be much simpler and lighter than the original web app

## What it is not

This project is not:

- a full clone of the original `9router` web application
- a dashboard UI
- a multi-client platform for every OpenAI-compatible tool
- a complete reimplementation of every translator path from the JS repo
- a hosted proxy service

It intentionally narrows scope so it can stay simple and always-on.

---

## How routing works

High-level flow:

```text
Claude Code
  -> http://127.0.0.1:4317/v1/messages
  -> 9router-go
  -> detect provider from model prefix
  -> translate Claude request into provider-specific request
  -> send request with stored OAuth token
  -> receive upstream response
  -> translate upstream response back to Claude format
  -> return response to Claude Code
```

Example:

```text
Claude Code model: cx/gpt-5.4-mini
```

means:

- `cx/` selects **Codex**
- upstream model becomes `gpt-5.4-mini`
- `9router-go` sends a Codex-style request upstream
- the result is returned to Claude Code as a Claude-style response

---

## Supported model prefixes

| Prefix | Provider | Example | Upstream model |
|---|---|---|---|
| `cx/` | Codex | `cx/gpt-5.4-mini` | `gpt-5.4-mini` |
| `gc/` | Gemini | `gc/gemini-2.5-pro` | `gemini-2.5-pro` |
| `ag/` | Antigravity | `ag/claude-sonnet-4-6` | `claude-sonnet-4-6` |

If a model does not use one of those prefixes, the daemon rejects it.

---

## Current implementation status

Implemented today:

- lightweight stdlib-first Go server
- SQLite-backed local token store
- OAuth login for:
  - Codex
  - Gemini
  - Antigravity
- Claude Code settings installer
- Linux systemd user-service installer
- Claude-compatible endpoints:
  - `GET /healthz`
  - `GET /v1/models`
  - `POST /v1/messages`
  - `POST /v1/messages/count_tokens`
  - `HEAD /v1`
- provider routing by model prefix
- Gemini request path aligned much more closely with original `9router`
- Codex OAuth and request path aligned much more closely with original `9router`
- Codex Responses API parsing and Claude response shaping improved substantially

Important caveat:

This project aims to be **close enough for Claude Code compatibility**, not a byte-for-byte reproduction of every internal behavior of the original JS codebase or the native upstream CLIs.

---

## Requirements

You should have:

- **Go 1.22+**
- **Claude Code** installed
- a browser available for OAuth login
- network access to the upstream providers

Optional but useful:

- `systemctl` on Linux for background service setup
- `git`

Check your environment:

```bash
go version
claude --version
```

---

## Install and first run

If you want the shortest possible path:

```bash
cd ../9router-go
go mod tidy
go build -o routerd ./cmd/routerd
./routerd login codex
./routerd login gemini
./routerd login antigravity
./routerd claude-install
./routerd serve
```

Then in another terminal:

```bash
curl http://127.0.0.1:4317/healthz
```

If you get a healthy response, open Claude Code and use models like:

- `cx/gpt-5.4`
- `cx/gpt-5.3-codex`
- `cx/gpt-5.4-mini`
- `gc/gemini-2.5-pro`
- `gc/gemini-2.5-flash`
- `ag/claude-sonnet-4-6`

---

## Detailed setup guide

## 1. Build the binary

From the `9router-go` directory:

```bash
go mod tidy
go build -o routerd ./cmd/routerd
```

You should now have:

```text
./routerd
```

Optional: place it on your `PATH`.

Example:

```bash
mkdir -p ~/bin
cp ./routerd ~/bin/routerd
```

Then run it as:

```bash
routerd serve
```

## 2. Log in to providers

Each provider is authenticated separately.

Run whichever providers you want to use:

```bash
./routerd login codex
./routerd login gemini
./routerd login antigravity
```

What happens during login:

1. the daemon starts a temporary localhost callback listener
2. your browser opens to the provider auth page
3. you authorize access
4. the provider redirects back to localhost
5. the daemon exchanges the code for tokens
6. the daemon stores tokens in SQLite

If login succeeds, you will see:

```text
login successful for codex
```

or the equivalent provider name.

## 3. Configure Claude Code

Run:

```bash
./routerd claude-install
```

This writes Claude Code settings into:

```text
~/.claude/settings.json
```

The installed configuration points Claude Code at your local daemon using:

- `ANTHROPIC_BASE_URL=http://127.0.0.1:4317`
- `ANTHROPIC_AUTH_TOKEN=dev-9router-go` by default

It also installs default Claude model aliases so that Claude Code chooses your preferred prefixed models.

Current defaults:

- Opus -> `cx/gpt-5.4`
- Sonnet -> `cx/gpt-5.3-codex`
- Haiku -> `cx/gpt-5.4-mini`

## 4. Start the daemon

Foreground mode:

```bash
./routerd serve
```

Default bind address:

```text
127.0.0.1:4317
```

You should see something like:

```text
listening on 127.0.0.1:4317
```

## 5. Verify the daemon

Health check:

```bash
curl http://127.0.0.1:4317/healthz
```

Count token probe:

```bash
curl -X POST http://127.0.0.1:4317/v1/messages/count_tokens \
  -H 'Authorization: Bearer dev-9router-go' \
  -H 'anthropic-version: 2023-06-01' \
  -H 'content-type: application/json' \
  -d '{
    "model": "cx/gpt-5.4-mini",
    "messages": [{"role": "user", "content": "hello"}]
  }'
```

Models list:

```bash
curl http://127.0.0.1:4317/v1/models
```

## 6. Run it in the background

### Linux: systemd user service

Install the service:

```bash
./routerd install-systemd
```

Then enable and start it:

```bash
systemctl --user daemon-reload
systemctl --user enable --now routerd
systemctl --user status routerd
```

View logs:

```bash
journalctl --user -u routerd -f
```

### macOS or manual backgrounding

There is currently no bundled launchd plist installer.

You can still run it manually in the background with something like:

```bash
nohup ./routerd serve > ~/.9router-go/routerd.log 2>&1 &
```

Then inspect logs with:

```bash
tail -f ~/.9router-go/routerd.log
```

---

## How Claude Code is configured

Claude Code is pointed at the daemon through `~/.claude/settings.json`.

The important env keys are:

```json
{
  "env": {
    "ANTHROPIC_AUTH_TOKEN": "dev-9router-go",
    "ANTHROPIC_BASE_URL": "http://127.0.0.1:4317"
  }
}
```

Important detail:

`ANTHROPIC_BASE_URL` must be the **root URL**, not `http://127.0.0.1:4317/v1`.

Claude Code appends `/v1/...` paths itself.

If you set `/v1` manually, you can end up with broken paths like:

```text
/v1/v1/messages
```

---

## How OAuth works

Provider OAuth state is stored locally after login.

### Codex

Codex login is implemented to behave much closer to the original `9router`/Codex flow:

- fixed callback port `1455`
- callback path `/auth/callback`
- localhost redirect behavior
- PKCE flow
- refresh token handling on 401/403
- Codex auth metadata stored locally, including:
  - `auth_mode=chatgpt`
  - derived `account_id` when available from token claims

### Gemini

Gemini login requires OAuth client credentials to be provided through environment variables before running `routerd login gemini`:

```bash
export ROUTERD_GEMINI_CLIENT_ID='your-google-client-id'
export ROUTERD_GEMINI_CLIENT_SECRET='your-google-client-secret'
```

Gemini is routed through the Cloud Code-oriented path rather than the plain public generative endpoint, because this aligns better with the user-token behavior needed for Claude Code-like agent use.

### Antigravity

Antigravity login also requires OAuth client credentials through environment variables:

```bash
export ROUTERD_ANTIGRAVITY_CLIENT_ID='your-google-client-id'
export ROUTERD_ANTIGRAVITY_CLIENT_SECRET='your-google-client-secret'
```

Antigravity is wrapped using the Gemini-like request style currently implemented in the project.

---

## How requests are translated

## Incoming request format

Claude Code sends Anthropic-style requests like:

```json
{
  "model": "cx/gpt-5.4-mini",
  "messages": [
    {"role": "user", "content": "hello"}
  ],
  "max_tokens": 32000,
  "stream": true
}
```

## Provider selection

The prefix in `model` determines the provider:

- `cx/` -> Codex
- `gc/` -> Gemini
- `ag/` -> Antigravity

## Codex translation

Claude-style requests are converted into a Codex/OpenAI Responses-style request envelope.

Key characteristics:

- model prefix stripped, e.g. `cx/gpt-5.4-mini` -> `gpt-5.4-mini`
- messages converted into Responses API-style `input`
- tools converted into function definitions when possible
- Codex-style default instructions applied when needed
- reasoning settings included
- Codex-specific headers added
- Responses API result converted back into Claude message blocks

## Gemini translation

Claude-style requests are converted into a Gemini/Cloud Code compatible wrapper.

Key characteristics:

- contents array built from Claude messages
- system prompt flattened into Gemini system instruction
- tool schemas sanitized for Gemini compatibility
- `max_tokens` forwarded as `maxOutputTokens`

## Antigravity translation

Antigravity currently uses a Gemini-like wrapping path with Antigravity-specific envelope fields.

---

## Commands

The binary supports these commands:

```text
routerd serve
routerd login codex
routerd login gemini
routerd login antigravity
routerd claude-install
routerd install-systemd [path-to-routerd]
```

### `routerd serve`

Starts the HTTP daemon.

### `routerd login <provider>`

Starts OAuth login flow for the given provider.

Supported providers:

- `codex`
- `gemini`
- `antigravity`

### `routerd claude-install`

Writes Claude Code configuration to `~/.claude/settings.json`.

### `routerd install-systemd [path-to-routerd]`

Installs a Linux user-level systemd service.

If no path is provided, the current executable path is used.

---

## Configuration reference

Environment variables:

| Variable | Default | Meaning |
|---|---|---|
| `ROUTERD_LISTEN` | `127.0.0.1:4317` | listen address |
| `ROUTERD_BASE_URL` | `http://127.0.0.1:4317` | base URL written to Claude settings and used in service config |
| `ROUTERD_API_KEY` | `dev-9router-go` | local auth token expected from Claude Code |
| `ROUTERD_DATA_DIR` | `~/.9router-go` | directory for SQLite state and local files |
| `ROUTERD_GEMINI_CLIENT_ID` | empty | Gemini OAuth client id |
| `ROUTERD_GEMINI_CLIENT_SECRET` | empty | Gemini OAuth client secret |
| `ROUTERD_ANTIGRAVITY_CLIENT_ID` | empty | Antigravity OAuth client id |
| `ROUTERD_ANTIGRAVITY_CLIENT_SECRET` | empty | Antigravity OAuth client secret |

Example custom run:

```bash
ROUTERD_LISTEN=127.0.0.1:7777 \
ROUTERD_BASE_URL=http://127.0.0.1:7777 \
ROUTERD_API_KEY=my-secret-token \
./routerd serve
```

If you change the API key or base URL, re-run:

```bash
./routerd claude-install
```

so Claude Code picks up the new values.

---

## API reference

## `GET /healthz`

Returns a simple health response.

Example:

```bash
curl http://127.0.0.1:4317/healthz
```

## `GET /v1/models`

Returns a static list of supported prefixed models.

Example:

```bash
curl http://127.0.0.1:4317/v1/models
```

## `HEAD /v1`

Compatibility probe used by Claude Code.

## `POST /v1/messages`

Main Claude-compatible chat endpoint.

Expected headers:

- `Authorization: Bearer <token>` or `x-api-key: <token>`
- `anthropic-version: 2023-06-01`
- `content-type: application/json`

Minimal example:

```bash
curl -X POST http://127.0.0.1:4317/v1/messages \
  -H 'Authorization: Bearer dev-9router-go' \
  -H 'anthropic-version: 2023-06-01' \
  -H 'content-type: application/json' \
  -d '{
    "model": "gc/gemini-2.5-flash",
    "max_tokens": 200,
    "messages": [
      {"role": "user", "content": "Say hello in one line."}
    ]
  }'
```

Streaming example:

```bash
curl -N -X POST http://127.0.0.1:4317/v1/messages \
  -H 'Authorization: Bearer dev-9router-go' \
  -H 'anthropic-version: 2023-06-01' \
  -H 'content-type: application/json' \
  -d '{
    "model": "cx/gpt-5.4-mini",
    "max_tokens": 200,
    "stream": true,
    "messages": [
      {"role": "user", "content": "Say hello."}
    ]
  }'
```

## `POST /v1/messages/count_tokens`

Returns an approximate token count for the incoming Claude-style request.

Example:

```bash
curl -X POST http://127.0.0.1:4317/v1/messages/count_tokens \
  -H 'Authorization: Bearer dev-9router-go' \
  -H 'anthropic-version: 2023-06-01' \
  -H 'content-type: application/json' \
  -d '{
    "model": "cx/gpt-5.4-mini",
    "messages": [
      {"role": "user", "content": "Count me"}
    ]
  }'
```

Note:

This is a local approximation, not an authoritative provider-side tokenization result.

---

## Storage and files

## State directory

Default state directory:

```text
~/.9router-go
```

## SQLite database

Database file:

```text
~/.9router-go/state.db
```

Stored metadata includes:

- access token
- refresh token
- ID token when present
- token type
- scope
- token expiry
- email if available
- project ID if available
- Codex account ID when derivable from token claims
- Codex auth mode metadata (`chatgpt`)

## Claude Code settings

Claude settings file:

```text
~/.claude/settings.json
```

## Linux systemd unit

Installed user service path:

```text
~/.config/systemd/user/routerd.service
```

---

## Provider notes

## Codex notes

Codex is the provider that has required the most compatibility work.

Current implementation highlights:

- OAuth flow made closer to native Codex behavior
- localhost callback handling
- Responses API style request shape
- Codex-style session/request headers
- 401/403 refresh retry path
- Responses SSE parsed into a JSON-like response object
- last non-empty assistant message chosen from Codex output
- function calls mapped back to Claude `tool_use` blocks

Important note:

Codex upstream requests can succeed even when Claude Code still refuses to visibly render the answer if the returned Claude-compatible response shape is not strict enough. The project has already improved this area significantly, but further tuning may still be needed as provider or client behavior changes.

## Gemini notes

Gemini support is aligned closer to the original `9router` project than a naive one-endpoint adapter.

Current behavior includes:

- Cloud Code-oriented endpoint usage
- Gemini CLI-like request envelope
- Gemini CLI-like headers
- schema sanitization for Claude Code tools

## Antigravity notes

Antigravity support exists in reduced form and currently shares parts of the Gemini-style wrapping approach.

---

## Claude Code behavior notes

Claude Code is an **agentic client**, not a simple one-prompt-one-request chat box.

That means a single user message may trigger multiple requests, for example:

- a streaming request
- one or more non-streaming requests
- retries
- context-management or tool-search related internal requests

So seeing multiple `/v1/messages` requests for one prompt is normal.

This is especially visible when:

- the client is probing compatibility
- the returned shape is not exactly what it expects
- stream and non-stream paths are both exercised

---

## Token and `max_tokens` notes

Claude Code often sends a high `max_tokens` value such as:

```text
32000
```

That value is received and logged by the router.

How it is used today:

- for **Gemini**, it is forwarded as `maxOutputTokens`
- for **Codex**, it may not be enforced upstream because Codex Responses API compatibility behavior is different and original `9router` also drops some unsupported fields on the Codex executor path
- for **count_tokens**, the daemon returns a local approximation only

So if you see logs like:

```text
max_tokens=32000
```

that usually means Claude Code asked for a large completion budget, not that the daemon invented the number.

---

## Troubleshooting

## Claude Code shows no output

Check these first:

1. Is the daemon running?

```bash
curl http://127.0.0.1:4317/healthz
```

2. Is Claude Code pointed at the root base URL, not `/v1`?

Correct:

```text
http://127.0.0.1:4317
```

Wrong:

```text
http://127.0.0.1:4317/v1
```

3. Are you logged in to the provider you selected?

```bash
./routerd login codex
./routerd login gemini
./routerd login antigravity
```

4. Does the model use the correct prefix?

Examples:

- `cx/gpt-5.4-mini`
- `gc/gemini-2.5-flash`
- `ag/claude-sonnet-4-6`

5. Watch daemon logs while sending a prompt.

If running in foreground, logs print to the terminal.

If using systemd:

```bash
journalctl --user -u routerd -f
```

## Login fails in browser flow

Try:

- making sure your browser can open localhost callback URLs
- retrying the login command
- verifying no other process is using the callback port for that provider flow

## Claude Code gets authentication errors

Ensure the auth token in `~/.claude/settings.json` matches the daemon config.

If you changed `ROUTERD_API_KEY`, run:

```bash
./routerd claude-install
```

again.

## Port already in use

Change the listen port:

```bash
ROUTERD_LISTEN=127.0.0.1:7777 \
ROUTERD_BASE_URL=http://127.0.0.1:7777 \
./routerd serve
```

Then re-run:

```bash
./routerd claude-install
```

## Gemini returns permission or quota errors

These usually mean one of:

- wrong token/session state
- quota exhaustion
- provider-side policy or scope issue

Re-login Gemini first:

```bash
./routerd login gemini
```

## Codex works upstream but Claude Code still does not render

This usually means the remaining mismatch is in the **Claude-compatible response shape**, not basic auth or request routing.

That is an area of active compatibility tuning.

---

## Security notes

- Tokens are stored locally on your machine in SQLite.
- The daemon binds to localhost by default.
- The default API key is intentionally simple for local use:

```text
dev-9router-go
```

If you want stricter local security, set a custom `ROUTERD_API_KEY` and reinstall Claude settings.

Example:

```bash
ROUTERD_API_KEY='replace-me-with-a-random-secret' ./routerd serve
```

Then:

```bash
./routerd claude-install
```

Do **not** expose the daemon publicly without adding proper network and auth controls.

---

## Development notes

Project layout:

```text
cmd/routerd                 CLI entrypoint
internal/app                HTTP server, command handlers, Claude endpoints
internal/oauth              provider OAuth + PKCE helpers
internal/claude             request/response translation logic
internal/upstream           provider HTTP clients and response parsing
internal/store              SQLite persistence
routerd.service             example systemd service file
```

Useful local loop:

```bash
cd ../9router-go
go build -o routerd ./cmd/routerd
./routerd serve
```

Then in another terminal, exercise the API with `curl` or Claude Code.

---

## Known limitations

- only Claude Code is supported as the intended client
- only Codex, Gemini, and Antigravity are supported upstreams
- count token results are approximate
- some upstream behaviors can drift over time
- Claude Code compatibility, especially for Codex streaming/tool paths, may still need future tuning
- no bundled macOS launchd installer yet
- this is not a full reimplementation of every original `9router` feature

---

## Also see

- [QUICKSTART.md](./QUICKSTART.md) for the shortest setup path
