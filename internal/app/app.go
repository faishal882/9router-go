package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/faishal/9router-go/internal/claude"
	"github.com/faishal/9router-go/internal/config"
	"github.com/faishal/9router-go/internal/oauth"
	"github.com/faishal/9router-go/internal/store"
	"github.com/faishal/9router-go/internal/upstream"
)

type App struct {
	Cfg      *config.Config
	Store    *store.Store
	Upstream *upstream.Client
}

func New(cfg *config.Config) *App {
	return &App{Cfg: cfg, Store: store.New(cfg.StatePath), Upstream: upstream.New()}
}

func (a *App) Login(ctx context.Context, provider string) error {
	res, err := oauth.Login(ctx, provider)
	if err != nil {
		return err
	}
	return a.Store.UpsertProvider(provider, res.Tokens)
}

func (a *App) ClaudeInstall() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	settings := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &settings)
	}
	env, _ := settings["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	env["ANTHROPIC_BASE_URL"] = strings.TrimRight(a.Cfg.BaseURL, "/")
	env["ANTHROPIC_AUTH_TOKEN"] = a.Cfg.APIKey
	env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = "cx/gpt-5.4"
	env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = "cx/gpt-5.3-codex"
	env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = "cx/gpt-5.4-mini"
	settings["env"] = env
	b, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return err
	}
	fmt.Println("updated", path)
	return nil
}

func (a *App) Serve(ctx context.Context) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", a.handleHealth)
	mux.HandleFunc("/v1", a.handleV1Root)
	mux.HandleFunc("/v1/models", a.handleModels)
	mux.HandleFunc("/v1/messages", a.handleMessages)
	mux.HandleFunc("/v1/messages/count_tokens", a.handleCountTokens)

	srv := &http.Server{Addr: a.Cfg.ListenAddr, Handler: logging(mux)}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	fmt.Println("listening on", a.Cfg.ListenAddr)
	err := srv.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	setAnthropicHeaders(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *App) handleV1Root(w http.ResponseWriter, r *http.Request) {
	setAnthropicHeaders(w)
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "service": "9router-go"})
}

func (a *App) handleModels(w http.ResponseWriter, r *http.Request) {
	setAnthropicHeaders(w)
	writeJSON(w, http.StatusOK, map[string]any{
		"data": []map[string]any{
			{"id": "cx/gpt-5.4", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.4-mini", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.3-codex", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.3-codex-xhigh", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.3-codex-high", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.3-codex-low", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.3-codex-none", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.3-codex-spark", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.2-codex", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.1-codex-max", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.1-codex", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.1-codex-mini", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5.1-codex-mini-high", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5-codex", "object": "model", "owned_by": "codex"},
			{"id": "cx/gpt-5-codex-mini", "object": "model", "owned_by": "codex"},
			{"id": "gc/gemini-3.1-pro-preview", "object": "model", "owned_by": "gemini"},
			{"id": "gc/gemini-3-flash-preview", "object": "model", "owned_by": "gemini"},
			{"id": "gc/gemini-2.5-pro", "object": "model", "owned_by": "gemini"},
			{"id": "gc/gemini-2.5-flash", "object": "model", "owned_by": "gemini"},
			{"id": "gc/gemini-2.5-flash-lite", "object": "model", "owned_by": "gemini"},
			{"id": "ag/claude-sonnet-4-6", "object": "model", "owned_by": "antigravity"},
		},
	})
}

func (a *App) handleMessages(w http.ResponseWriter, r *http.Request) {
	setAnthropicHeaders(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	fmt.Printf("messages auth headers: x-api-key=%t bearer=%t anthropic-version=%q anthropic-beta=%q\n", r.Header.Get("x-api-key") != "", strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "), r.Header.Get("anthropic-version"), r.Header.Get("anthropic-beta"))
	if !a.authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{"type": "authentication_error", "message": "invalid auth token"}})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var req claude.Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fmt.Printf("messages decode error: %v\n", err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	fmt.Printf("messages model=%q stream=%v max_tokens=%d messages=%d\n", req.Model, req.Stream, req.MaxTokens, len(req.Messages))
	provider, upstreamModel, err := claude.ProviderFromModel(req.Model)
	if err != nil {
		fmt.Printf("provider parse error: %v\n", err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	tok, ok, err := a.Store.Provider(provider)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !ok || tok.AccessToken == "" {
		fmt.Printf("provider %s not logged in\n", provider)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("provider %s not logged in", provider)})
		return
	}

	ctx := r.Context()
	var text string
	var result *upstream.Result
	var callErr error
	var resp claude.Response
	bodyForCodex := claude.ClaudeToCodexResponses(req, upstreamModel)
	bodyForGemini := claude.WrapGeminiCLI(req, upstreamModel, tok.ProjectID, tok.Email)
	bodyForAntigravity := claude.WrapAntigravity(req, upstreamModel, tok.ProjectID, tok.Email)

	switch provider {
	case "codex":
		result, callErr = a.Upstream.Codex(ctx, tok, upstreamModel, bodyForCodex)
		if result != nil {
			resp = claude.AnthropicResponseFromOpenAIResponses(req.Model, result.Raw)
			if result.Text != "" {
				text = result.Text
			} else {
				text = claude.OpenAIText(result.Raw)
			}
		}
	case "gemini":
		result, callErr = a.Upstream.Gemini(ctx, tok, upstreamModel, bodyForGemini)
		if result != nil {
			text = claude.GeminiText(result.Raw)
		}
	case "antigravity":
		result, callErr = a.Upstream.Antigravity(ctx, tok, upstreamModel, bodyForAntigravity)
		if result != nil {
			text = claude.GeminiText(result.Raw)
		}
	default:
		callErr = fmt.Errorf("unsupported provider %s", provider)
	}
	if callErr != nil {
		if strings.Contains(callErr.Error(), "failed: 401") || strings.Contains(callErr.Error(), "failed: 403") {
			if refreshed, err := oauth.Refresh(ctx, provider, tok); err == nil {
				_ = a.Store.UpsertProvider(provider, refreshed)
				tok = refreshed
				switch provider {
				case "codex":
					result, callErr = a.Upstream.Codex(ctx, tok, upstreamModel, bodyForCodex)
					if result != nil {
						resp = claude.AnthropicResponseFromOpenAIResponses(req.Model, result.Raw)
						if result.Text != "" {
							text = result.Text
						} else {
							text = claude.OpenAIText(result.Raw)
						}
					}
				case "gemini":
					result, callErr = a.Upstream.Gemini(ctx, tok, upstreamModel, bodyForGemini)
					if result != nil {
						text = claude.GeminiText(result.Raw)
					}
				case "antigravity":
					result, callErr = a.Upstream.Antigravity(ctx, tok, upstreamModel, bodyForAntigravity)
					if result != nil {
						text = claude.GeminiText(result.Raw)
					}
				}
			}
		}
		if callErr != nil {
			fmt.Printf("upstream call error: %v\n", callErr)
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": callErr.Error()})
			return
		}
	}
	fmt.Printf("upstream success provider=%s upstreamModel=%q text_len=%d\n", provider, upstreamModel, len(text))
	if resp.ID == "" {
		resp = claude.AnthropicResponse(req.Model, text)
	}
	if req.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		flusher, _ := w.(http.Flusher)
		for _, evt := range claude.SyntheticSSE(resp) {
			fmt.Fprintf(w, "event: %s\n", evt.Event)
			fmt.Fprintf(w, "data: %s\n\n", claude.MarshalEventData(evt.Data))
			if flusher != nil {
				flusher.Flush()
			}
		}
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) handleCountTokens(w http.ResponseWriter, r *http.Request) {
	setAnthropicHeaders(w)
	fmt.Printf("count_tokens auth headers: x-api-key=%t bearer=%t anthropic-version=%q\n", r.Header.Get("x-api-key") != "", strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "), r.Header.Get("anthropic-version"))
	if !a.authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{"type": "authentication_error", "message": "invalid auth token"}})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var req claude.Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fmt.Printf("count_tokens decode error: %v\n", err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	fmt.Printf("count_tokens model=%q messages=%d\n", req.Model, len(req.Messages))
	writeJSON(w, http.StatusOK, claude.CountTokens(req))
}

func (a *App) authorized(r *http.Request) bool {
	if got := r.Header.Get("x-api-key"); got != "" {
		return got == a.Cfg.APIKey
	}
	auth := r.Header.Get("Authorization")
	return strings.TrimPrefix(auth, "Bearer ") == a.Cfg.APIKey
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func setAnthropicHeaders(w http.ResponseWriter) {
	w.Header().Set("anthropic-version", "2023-06-01")
	w.Header().Set("access-control-allow-origin", "*")
	w.Header().Set("access-control-allow-headers", "content-type,x-api-key,authorization,anthropic-version,anthropic-beta")
	w.Header().Set("access-control-allow-methods", "GET,POST,OPTIONS")
}

func logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Printf("%s %s\n", r.Method, r.URL.Path)
		next.ServeHTTP(w, r)
	})
}

func ClaudeInstalled() bool {
	_, err := exec.LookPath("claude")
	return err == nil
}

func (a *App) InstallSystemdUserService(binaryPath string) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("systemd installer only supported on linux")
	}
	if binaryPath == "" {
		path, err := os.Executable()
		if err != nil {
			return err
		}
		binaryPath = path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	serviceDir := filepath.Join(home, ".config", "systemd", "user")
	servicePath := filepath.Join(serviceDir, "routerd.service")
	if err := os.MkdirAll(serviceDir, 0o755); err != nil {
		return err
	}
	content := fmt.Sprintf(`[Unit]
Description=9router-go local AI router
After=network.target

[Service]
Type=simple
ExecStart=%s serve
Restart=always
RestartSec=2
Environment=ROUTERD_LISTEN=%s
Environment=ROUTERD_BASE_URL=%s
Environment=ROUTERD_API_KEY=%s

[Install]
WantedBy=default.target
`, binaryPath, a.Cfg.ListenAddr, a.Cfg.BaseURL, a.Cfg.APIKey)
	if err := os.WriteFile(servicePath, []byte(content), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"--user", "daemon-reload"}, {"--user", "enable", "--now", "routerd.service"}} {
		cmd := exec.Command("systemctl", args...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("systemctl %s: %w", strings.Join(args, " "), err)
		}
	}
	fmt.Println("installed", servicePath)
	return nil
}
