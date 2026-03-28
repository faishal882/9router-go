package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/faishal/9router-go/internal/store"
)

type Client struct {
	http *http.Client
}

type Result struct {
	Text string
	Raw  map[string]any
}

type codexSSEState struct {
	ResponseID string
	CreatedAt  int64
	Status     string
	Usage      map[string]any
	Items      map[int]map[string]any
}

func New() *Client {
	return &Client{http: &http.Client{Timeout: 120 * time.Second}}
}

func (c *Client) Codex(ctx context.Context, tok store.TokenSet, model string, body any) (*Result, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://chatgpt.com/backend-api/codex/responses", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("originator", "codex-cli")
	req.Header.Set("User-Agent", "codex-cli/1.0.18 (linux; x64)")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("session_id", fmt.Sprintf("%d-%s", time.Now().UnixMilli(), randomSuffix()))
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	rawBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("upstream https://chatgpt.com/backend-api/codex/responses failed: %d %s", resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}
	parsed, text := parseCodexResponse(rawBody)
	if parsed == nil {
		parsed = map[string]any{"text": text}
	}
	return &Result{Raw: parsed, Text: text}, nil
}

func (c *Client) Gemini(ctx context.Context, tok store.TokenSet, model string, envelope any) (*Result, error) {
	return c.postJSON(ctx, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", map[string]string{
		"Authorization":    "Bearer " + tok.AccessToken,
		"Content-Type":     "application/json",
		"User-Agent":       geminiCLIUserAgent(model),
		"X-Goog-Api-Client": "google-genai-sdk/1.41.0 gl-node/v22.19.0",
		"Accept":           "application/json",
	}, envelope)
}

func (c *Client) Antigravity(ctx context.Context, tok store.TokenSet, model string, envelope any) (*Result, error) {
	return c.postJSON(ctx, "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", map[string]string{
		"Authorization":    "Bearer " + tok.AccessToken,
		"Content-Type":     "application/json",
		"User-Agent":       "antigravity/1.107.0",
		"x-request-source": "local",
	}, envelope)
}

func geminiCLIUserAgent(model string) string {
	osName := runtime.GOOS
	if osName == "win32" {
		osName = "windows"
	}
	if model == "" {
		model = "unknown"
	}
	return fmt.Sprintf("GeminiCLI/0.31.0/%s (%s; %s)", model, osName, runtime.GOARCH)
}

func randomSuffix() string {
	return strings.ReplaceAll(fmt.Sprintf("%d", time.Now().UnixNano()), "-", "")
}

func parseCodexResponse(raw []byte) (map[string]any, string) {
	var asJSON map[string]any
	if err := json.Unmarshal(raw, &asJSON); err == nil {
		return asJSON, extractCodexTextFromJSON(asJSON)
	}
	parsed := convertCodexSSEToJSON(raw)
	return parsed, extractCodexTextFromJSON(parsed)
}

func extractCodexTextFromJSON(body map[string]any) string {
	if body == nil {
		return ""
	}
	if text, _ := body["text"].(string); text != "" {
		return text
	}
	output, _ := body["output"].([]any)
	if len(output) == 0 {
		return ""
	}
	messages := make([]map[string]any, 0)
	for _, item := range output {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		if typ, _ := m["type"].(string); typ == "message" {
			messages = append(messages, m)
		}
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if text := textFromCodexMessage(messages[i]); text != "" {
			return text
		}
	}
	if len(messages) > 0 {
		return textFromCodexMessage(messages[len(messages)-1])
	}
	return ""
}

func textFromCodexMessage(item map[string]any) string {
	content, _ := item["content"].([]any)
	if len(content) == 0 {
		return ""
	}
	for _, c := range content {
		cm, _ := c.(map[string]any)
		if cm == nil {
			continue
		}
		if typ, _ := cm["type"].(string); typ == "output_text" {
			if t, _ := cm["text"].(string); t != "" {
				return t
			}
		}
	}
	for _, c := range content {
		cm, _ := c.(map[string]any)
		if cm == nil {
			continue
		}
		if t, _ := cm["text"].(string); t != "" {
			return t
		}
	}
	return ""
}

func convertCodexSSEToJSON(raw []byte) map[string]any {
	state := codexSSEState{
		CreatedAt: time.Now().Unix(),
		Status:    "in_progress",
		Usage:     map[string]any{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0},
		Items:     map[int]map[string]any{},
	}
	messages := strings.Split(string(raw), "\n\n")
	for _, msg := range messages {
		processCodexSSEMessage(msg, &state)
	}
	maxIndex := -1
	for idx := range state.Items {
		if idx > maxIndex {
			maxIndex = idx
		}
	}
	output := make([]any, 0)
	for i := 0; i <= maxIndex; i++ {
		if item, ok := state.Items[i]; ok {
			output = append(output, item)
		} else {
			output = append(output, map[string]any{"type": "message", "content": []any{}, "role": "assistant"})
		}
	}
	return map[string]any{
		"id":         fallbackString(state.ResponseID, fmt.Sprintf("resp_%d", time.Now().UnixNano())),
		"object":     "response",
		"created_at": state.CreatedAt,
		"status":     state.Status,
		"output":     output,
		"usage":      state.Usage,
	}
}

func processCodexSSEMessage(msg string, state *codexSSEState) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	var eventType, dataStr string
	for _, line := range strings.Split(msg, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "event:") {
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		}
		if strings.HasPrefix(line, "data:") {
			dataStr = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
	if eventType == "" || dataStr == "" || dataStr == "[DONE]" {
		return
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(dataStr), &parsed); err != nil {
		return
	}
	switch eventType {
	case "response.created":
		if resp, _ := parsed["response"].(map[string]any); resp != nil {
			state.ResponseID = fallbackString(anyString(resp["id"]), state.ResponseID)
			state.CreatedAt = anyInt64(resp["created_at"], state.CreatedAt)
		}
	case "response.output_item.done":
		idx := anyInt(parsed["output_index"], 0)
		if item, _ := parsed["item"].(map[string]any); item != nil {
			state.Items[idx] = item
		}
	case "response.completed":
		state.Status = "completed"
		if resp, _ := parsed["response"].(map[string]any); resp != nil {
			if usage, _ := resp["usage"].(map[string]any); usage != nil {
				state.Usage = usage
			}
		}
	case "response.failed":
		state.Status = "failed"
	}
}

func anyString(v any) string {
	s, _ := v.(string)
	return s
}

func anyInt(v any, fallback int) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	default:
		return fallback
	}
}

func anyInt64(v any, fallback int64) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int:
		return int64(x)
	case int64:
		return x
	default:
		return fallback
	}
}

func fallbackString(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

func (c *Client) postJSON(ctx context.Context, endpoint string, headers map[string]string, payload any) (*Result, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	rawBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("upstream %s failed: %d %s", endpoint, resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}
	var out map[string]any
	if err := json.Unmarshal(rawBody, &out); err != nil {
		return nil, fmt.Errorf("decode upstream response: %w", err)
	}
	return &Result{Raw: out}, nil
}
