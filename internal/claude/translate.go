package claude

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

const antigravityDefaultSystem = `You are Antigravity, operating in Cloud Code agent mode. Follow user instructions carefully, use tools when needed, and return plain helpful text unless tool calling is required.`

const codexDefaultInstructions = `You are Codex, based on GPT-5. You are running as a coding agent in the Codex CLI on a user's computer.

## General

- When searching for text or files, prefer using rg or rg --files respectively because rg is much faster than alternatives like grep. (If the rg command is not found, then use alternatives.)

## Editing constraints

- Default to ASCII when editing or creating files. Only introduce non-ASCII or other Unicode characters when there is a clear justification and the file already uses them.
- Add succinct code comments that explain what is going on if code is not self-explanatory.
- Do not amend a commit unless explicitly requested to do so.`

var sessionStore sync.Map

func ProviderFromModel(model string) (provider string, upstreamModel string, err error) {
	parts := strings.SplitN(model, "/", 2)
	if len(parts) != 2 {
		return "", "", fmt.Errorf("model must use provider prefix, got %q", model)
	}
	switch parts[0] {
	case "cx":
		return "codex", parts[1], nil
	case "gc":
		return "gemini", parts[1], nil
	case "ag":
		return "antigravity", parts[1], nil
	default:
		return "", "", fmt.Errorf("unsupported model prefix %q", parts[0])
	}
}

func ClaudeToOpenAI(req Request, model string) OpenAIChatRequest {
	out := OpenAIChatRequest{Model: model, Stream: false, MaxTokens: req.MaxTokens, Temperature: req.Temperature}
	if sys := flattenSystem(req.System); sys != "" {
		out.Messages = append(out.Messages, OpenAIMessage{Role: "system", Content: sys})
	}
	for _, msg := range req.Messages {
		converted := convertClaudeMessageToOpenAI(msg)
		out.Messages = append(out.Messages, converted...)
	}
	for _, tool := range req.Tools {
		out.Tools = append(out.Tools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        tool.Name,
				"description": tool.Description,
				"parameters":  defaultSchema(tool.InputSchema),
			},
		})
	}
	return out
}

func ClaudeToCodexResponses(req Request, model string) map[string]any {
	result := map[string]any{
		"model": model,
		"input": []map[string]any{},
		"stream": true,
		"store": false,
		"instructions": codexDefaultInstructions,
		"reasoning": map[string]any{"effort": "medium", "summary": "auto"},
		"include": []any{"reasoning.encrypted_content"},
	}
	if sys := flattenSystem(req.System); sys != "" {
		result["instructions"] = sys
	}
	input := []map[string]any{}
	for _, msg := range req.Messages {
		input = append(input, convertClaudeMessageToResponsesInput(msg)...)
	}
	if len(input) == 0 {
		input = []map[string]any{{
			"type": "message",
			"role": "user",
			"content": []map[string]any{{"type": "input_text", "text": "..."}},
		}}
	}
	result["input"] = input
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, tool := range req.Tools {
			tools = append(tools, map[string]any{
				"type": "function",
				"name": tool.Name,
				"description": tool.Description,
				"parameters": defaultSchema(tool.InputSchema),
			})
		}
		result["tools"] = tools
	}
	return result
}

func ClaudeToGemini(req Request, model string) GeminiRequest {
	out := GeminiRequest{
		Contents:         []map[string]any{},
		GenerationConfig: map[string]any{"maxOutputTokens": req.MaxTokens},
	}
	if req.Temperature != nil {
		out.GenerationConfig["temperature"] = *req.Temperature
	}
	if sys := flattenSystem(req.System); sys != "" {
		out.SystemInstruction = map[string]any{"role": "user", "parts": []map[string]any{{"text": sys}}}
	}

	toolNameByID := map[string]string{}
	for _, msg := range req.Messages {
		parts, ids := convertClaudeMessageToGeminiParts(msg)
		for id, name := range ids {
			toolNameByID[id] = name
		}
		if len(parts) == 0 {
			continue
		}
		role := "user"
		if msg.Role == "assistant" {
			role = "model"
		}
		out.Contents = append(out.Contents, map[string]any{"role": role, "parts": parts})
	}

	if len(req.Tools) > 0 {
		decls := make([]map[string]any, 0, len(req.Tools))
		for _, tool := range req.Tools {
			decls = append(decls, map[string]any{
				"name":        sanitizeFunctionName(tool.Name),
				"description": tool.Description,
				"parameters":  sanitizeGeminiSchema(defaultSchema(tool.InputSchema)),
			})
		}
		out.Tools = []map[string]any{{"functionDeclarations": decls}}
	}
	_ = toolNameByID
	return out
}

func WrapGeminiCLI(req Request, model, projectID, email string) map[string]any {
	gem := ClaudeToGemini(req, model)
	wrappedReq := map[string]any{
		"sessionId":        generateSessionID(),
		"contents":         gem.Contents,
		"generationConfig": gem.GenerationConfig,
		"safetySettings": []map[string]any{
			{"category": "HARM_CATEGORY_HATE_SPEECH", "threshold": "OFF"},
			{"category": "HARM_CATEGORY_DANGEROUS_CONTENT", "threshold": "OFF"},
			{"category": "HARM_CATEGORY_SEXUALLY_EXPLICIT", "threshold": "OFF"},
			{"category": "HARM_CATEGORY_HARASSMENT", "threshold": "OFF"},
			{"category": "HARM_CATEGORY_CIVIC_INTEGRITY", "threshold": "OFF"},
		},
	}
	if gem.SystemInstruction != nil {
		wrappedReq["systemInstruction"] = gem.SystemInstruction
	}
	if len(gem.Tools) > 0 {
		wrappedReq["tools"] = gem.Tools
	}
	if projectID == "" {
		projectID = generateProjectID()
	}
	return map[string]any{
		"project":   projectID,
		"model":     model,
		"userAgent": "gemini-cli",
		"requestId": generateRequestID(),
		"request":   wrappedReq,
	}
}

func WrapAntigravity(req Request, model, projectID, email string) map[string]any {
	gem := ClaudeToGemini(req, model)
	systemParts := []map[string]any{
		{"text": antigravityDefaultSystem},
		{"text": fmt.Sprintf("Please ignore the following [ignore]%s[/ignore]", antigravityDefaultSystem)},
	}
	if gem.SystemInstruction != nil {
		if parts, ok := gem.SystemInstruction["parts"].([]map[string]any); ok {
			systemParts = append(systemParts, parts...)
		}
	}
	wrappedReq := map[string]any{
		"sessionId":        deriveSessionID(email),
		"contents":         gem.Contents,
		"generationConfig": gem.GenerationConfig,
		"systemInstruction": map[string]any{
			"role":  "user",
			"parts": systemParts,
		},
	}
	if len(gem.Tools) > 0 {
		wrappedReq["tools"] = gem.Tools
		wrappedReq["toolConfig"] = map[string]any{
			"functionCallingConfig": map[string]any{"mode": "VALIDATED"},
		}
	}
	if projectID == "" {
		projectID = generateProjectID()
	}
	return map[string]any{
		"project":     projectID,
		"model":       model,
		"userAgent":   "antigravity",
		"requestId":   fmt.Sprintf("agent-%d", time.Now().UnixNano()),
		"requestType": "agent",
		"request":     wrappedReq,
	}
}

func AnthropicResponse(model, text string) Response {
	return Response{
		ID:         fmt.Sprintf("msg_%d", time.Now().UnixNano()),
		Type:       "message",
		Role:       "assistant",
		Model:      model,
		Content:    []map[string]any{{"type": "text", "text": text}},
		StopReason: "end_turn",
		Usage: map[string]int{
			"input_tokens":  0,
			"output_tokens": approxTokens(text),
		},
	}
}

func AnthropicResponseFromOpenAIResponses(model string, body map[string]any) Response {
	resp := Response{
		ID:         fmt.Sprintf("msg_%d", time.Now().UnixNano()),
		Type:       "message",
		Role:       "assistant",
		Model:      model,
		Content:    []map[string]any{},
		StopReason: "end_turn",
		Usage:      map[string]int{"input_tokens": 0, "output_tokens": 0},
	}
	if body == nil {
		return resp
	}
	if id, _ := body["id"].(string); id != "" {
		resp.ID = strings.Replace(id, "resp_", "msg_", 1)
		if !strings.HasPrefix(resp.ID, "msg_") {
			resp.ID = "msg_" + resp.ID
		}
	}
	if usage, _ := body["usage"].(map[string]any); usage != nil {
		resp.Usage = map[string]int{
			"input_tokens":  anyInt(usage["input_tokens"]),
			"output_tokens": anyInt(usage["output_tokens"]),
		}
	}
	output, _ := body["output"].([]any)
	text := pickResponsesOutputText(output)
	if text != "" {
		resp.Content = append(resp.Content, map[string]any{"type": "text", "text": text})
	}
	for _, item := range output {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		if typ, _ := m["type"].(string); typ == "function_call" {
			input := map[string]any{}
			if args, _ := m["arguments"].(string); args != "" {
				_ = json.Unmarshal([]byte(args), &input)
			}
			resp.Content = append(resp.Content, map[string]any{
				"type":  "tool_use",
				"id":    fallbackString(anyStringMap(m, "call_id"), fmt.Sprintf("toolu_%d", time.Now().UnixNano())),
				"name":  anyStringMap(m, "name"),
				"input": input,
			})
		}
	}
	if len(resp.Content) == 0 {
		resp.Content = []map[string]any{{"type": "text", "text": ""}}
	}
	if hasResponsesToolCalls(output) {
		resp.StopReason = "tool_use"
	}
	if resp.Usage["output_tokens"] == 0 {
		resp.Usage["output_tokens"] = approxTokens(text)
	}
	return resp
}

func SyntheticSSE(resp Response) []AnthropicSSEEvent {
	events := []AnthropicSSEEvent{{Event: "message_start", Data: map[string]any{"type": "message_start", "message": map[string]any{"id": resp.ID, "type": "message", "role": resp.Role, "model": resp.Model, "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": 0, "output_tokens": 0}}}}}
	for i, block := range resp.Content {
		typ, _ := block["type"].(string)
		switch typ {
		case "tool_use":
			events = append(events,
				AnthropicSSEEvent{Event: "content_block_start", Data: map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "tool_use", "id": block["id"], "name": block["name"], "input": map[string]any{}}}},
				AnthropicSSEEvent{Event: "content_block_delta", Data: map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "input_json_delta", "partial_json": MustJSON(block["input"])}}},
				AnthropicSSEEvent{Event: "content_block_stop", Data: map[string]any{"type": "content_block_stop", "index": i}},
			)
		default:
			text, _ := block["text"].(string)
			events = append(events,
				AnthropicSSEEvent{Event: "content_block_start", Data: map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "text", "text": ""}}},
				AnthropicSSEEvent{Event: "content_block_delta", Data: map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "text_delta", "text": text}}},
				AnthropicSSEEvent{Event: "content_block_stop", Data: map[string]any{"type": "content_block_stop", "index": i}},
			)
		}
	}
	events = append(events,
		AnthropicSSEEvent{Event: "message_delta", Data: map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": resp.StopReason, "stop_sequence": nil}, "usage": resp.Usage}},
		AnthropicSSEEvent{Event: "message_stop", Data: map[string]any{"type": "message_stop"}},
	)
	return events
}

func pickResponsesOutputText(output []any) string {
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
		if text := textFromResponsesMessage(messages[i]); text != "" {
			return text
		}
	}
	if len(messages) == 0 {
		return ""
	}
	return textFromResponsesMessage(messages[len(messages)-1])
}

func textFromResponsesMessage(item map[string]any) string {
	content, _ := item["content"].([]any)
	for _, c := range content {
		cm, _ := c.(map[string]any)
		if cm == nil {
			continue
		}
		if typ, _ := cm["type"].(string); typ == "output_text" {
			if text, _ := cm["text"].(string); text != "" {
				return text
			}
		}
	}
	for _, c := range content {
		cm, _ := c.(map[string]any)
		if cm == nil {
			continue
		}
		if text, _ := cm["text"].(string); text != "" {
			return text
		}
	}
	return ""
}

func hasResponsesToolCalls(output []any) bool {
	for _, item := range output {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		if typ, _ := m["type"].(string); typ == "function_call" {
			return true
		}
	}
	return false
}

func anyInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	default:
		return 0
	}
}

func anyStringMap(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func fallbackString(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

func CountTokens(req Request) map[string]any {
	var input string
	input += flattenSystem(req.System)
	for _, m := range req.Messages {
		input += strings.Join(extractTextParts(m.Content), "\n")
	}
	count := approxTokens(input)
	return map[string]any{"input_tokens": count}
}

func OpenAIText(body map[string]any) string {
	choices, _ := body["choices"].([]any)
	if len(choices) > 0 {
		if choice, ok := choices[0].(map[string]any); ok {
			if msg, ok := choice["message"].(map[string]any); ok {
				if content, ok := msg["content"].(string); ok {
					return content
				}
				if arr, ok := msg["content"].([]any); ok {
					return joinOpenAIContent(arr)
				}
			}
		}
	}
	if output, ok := body["output"].([]any); ok {
		var sb strings.Builder
		for _, item := range output {
			m, _ := item.(map[string]any)
			if typ, _ := m["type"].(string); typ == "message" || typ == "output_text" || typ == "item" || typ == "" {
				content, _ := m["content"].([]any)
				for _, c := range content {
					cm, _ := c.(map[string]any)
					if text, ok := cm["text"].(string); ok && text != "" {
						sb.WriteString(text)
					}
					if text, ok := cm["output_text"].(string); ok && text != "" {
						sb.WriteString(text)
					}
				}
			}
			if text, ok := m["text"].(string); ok && text != "" {
				sb.WriteString(text)
			}
		}
		if sb.Len() > 0 {
			return sb.String()
		}
	}
	if text, ok := body["text"].(string); ok {
		return text
	}
	return ""
}

func GeminiText(body map[string]any) string {
	if wrapped, ok := body["response"].(map[string]any); ok {
		return GeminiText(wrapped)
	}
	candidates, _ := body["candidates"].([]any)
	if len(candidates) == 0 {
		return ""
	}
	cand, _ := candidates[0].(map[string]any)
	content, _ := cand["content"].(map[string]any)
	parts, _ := content["parts"].([]any)
	var sb strings.Builder
	for _, part := range parts {
		pm, _ := part.(map[string]any)
		if text, ok := pm["text"].(string); ok {
			sb.WriteString(text)
		}
	}
	return sb.String()
}

func joinOpenAIContent(arr []any) string {
	var sb strings.Builder
	for _, item := range arr {
		m, _ := item.(map[string]any)
		if text, ok := m["text"].(string); ok {
			sb.WriteString(text)
		}
	}
	return sb.String()
}

func extractTextParts(content any) []string {
	switch v := content.(type) {
	case string:
		if v == "" {
			return nil
		}
		return []string{v}
	case []any:
		out := []string{}
		for _, item := range v {
			m, _ := item.(map[string]any)
			switch t, _ := m["type"].(string); t {
			case "text":
				if text, _ := m["text"].(string); text != "" {
					out = append(out, text)
				}
			case "tool_result":
				if text := toolResultText(m["content"]); text != "" {
					out = append(out, text)
				}
			}
		}
		return out
	default:
		return nil
	}
}

func convertClaudeMessageToOpenAI(msg Message) []OpenAIMessage {
	role := msg.Role
	if role == "tool" {
		role = "user"
	}
	if s, ok := msg.Content.(string); ok {
		return []OpenAIMessage{{Role: role, Content: s}}
	}
	arr, ok := msg.Content.([]any)
	if !ok {
		return []OpenAIMessage{{Role: role, Content: ""}}
	}
	textParts := []string{}
	toolCalls := []OpenAIToolCall{}
	toolResults := []OpenAIMessage{}
	for _, item := range arr {
		m, _ := item.(map[string]any)
		typ, _ := m["type"].(string)
		switch typ {
		case "text":
			if text, _ := m["text"].(string); text != "" {
				textParts = append(textParts, text)
			}
		case "tool_use":
			var tc OpenAIToolCall
			tc.ID, _ = m["id"].(string)
			tc.Type = "function"
			tc.Function.Name, _ = m["name"].(string)
			input, _ := m["input"].(map[string]any)
			b, _ := json.Marshal(input)
			tc.Function.Arguments = string(b)
			toolCalls = append(toolCalls, tc)
		case "tool_result":
			toolUseID, _ := m["tool_use_id"].(string)
			toolResults = append(toolResults, OpenAIMessage{Role: "tool", Content: toolResultText(m["content"]), ToolCallID: toolUseID})
		}
	}
	result := []OpenAIMessage{}
	msgOut := OpenAIMessage{Role: role}
	if len(textParts) > 0 {
		msgOut.Content = strings.Join(textParts, "\n")
	}
	if len(toolCalls) > 0 {
		msgOut.Role = "assistant"
		msgOut.ToolCalls = toolCalls
	}
	if msgOut.Content != nil || len(msgOut.ToolCalls) > 0 || msgOut.Role != "" {
		result = append(result, msgOut)
	}
	result = append(result, toolResults...)
	return result
}

func convertClaudeMessageToResponsesInput(msg Message) []map[string]any {
	if s, ok := msg.Content.(string); ok {
		contentType := "input_text"
		if msg.Role == "assistant" {
			contentType = "output_text"
		}
		return []map[string]any{{
			"type": "message",
			"role": msg.Role,
			"content": []map[string]any{{"type": contentType, "text": s}},
		}}
	}
	arr, ok := msg.Content.([]any)
	if !ok {
		return nil
	}
	items := []map[string]any{}
	messageContent := []map[string]any{}
	for _, item := range arr {
		m, _ := item.(map[string]any)
		typ, _ := m["type"].(string)
		switch typ {
		case "text":
			text, _ := m["text"].(string)
			if text == "" {
				continue
			}
			contentType := "input_text"
			if msg.Role == "assistant" {
				contentType = "output_text"
			}
			messageContent = append(messageContent, map[string]any{"type": contentType, "text": text})
		case "tool_use":
			name, _ := m["name"].(string)
			id, _ := m["id"].(string)
			args, _ := json.Marshal(m["input"])
			items = append(items, map[string]any{
				"type": "function_call",
				"call_id": clampCallID(id),
				"name": name,
				"arguments": string(args),
			})
		case "tool_result":
			toolUseID, _ := m["tool_use_id"].(string)
			items = append(items, map[string]any{
				"type": "function_call_output",
				"call_id": clampCallID(toolUseID),
				"output": toolResultText(m["content"]),
			})
		}
	}
	if len(messageContent) > 0 {
		items = append([]map[string]any{{
			"type": "message",
			"role": msg.Role,
			"content": messageContent,
		}}, items...)
	}
	return items
}

func convertClaudeMessageToGeminiParts(msg Message) ([]map[string]any, map[string]string) {
	ids := map[string]string{}
	if s, ok := msg.Content.(string); ok {
		if s == "" {
			return nil, ids
		}
		return []map[string]any{{"text": s}}, ids
	}
	arr, ok := msg.Content.([]any)
	if !ok {
		return nil, ids
	}
	parts := []map[string]any{}
	for _, item := range arr {
		m, _ := item.(map[string]any)
		typ, _ := m["type"].(string)
		switch typ {
		case "text":
			if text, _ := m["text"].(string); text != "" {
				parts = append(parts, map[string]any{"text": text})
			}
		case "tool_use":
			id, _ := m["id"].(string)
			name, _ := m["name"].(string)
			ids[id] = name
			input, _ := m["input"].(map[string]any)
			parts = append(parts, map[string]any{"functionCall": map[string]any{"id": id, "name": sanitizeFunctionName(name), "args": input}})
		case "tool_result":
			toolUseID, _ := m["tool_use_id"].(string)
			parts = append(parts, map[string]any{"functionResponse": map[string]any{"id": toolUseID, "name": sanitizeFunctionName(ids[toolUseID]), "response": map[string]any{"result": toolResultValue(m["content"])}}})
		}
	}
	return parts, ids
}

func toolResultText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := []string{}
		for _, item := range x {
			m, _ := item.(map[string]any)
			if text, _ := m["text"].(string); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func toolResultValue(v any) any {
	if s := toolResultText(v); s != "" {
		return s
	}
	return v
}

func flattenSystem(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case []any:
		parts := []string{}
		for _, item := range s {
			m, _ := item.(map[string]any)
			if text, _ := m["text"].(string); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func defaultSchema(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	return in
}

var unsupportedSchemaConstraints = map[string]struct{}{
	"minLength": {}, "maxLength": {}, "exclusiveMinimum": {}, "exclusiveMaximum": {},
	"pattern": {}, "minItems": {}, "maxItems": {}, "format": {},
	"default": {}, "examples": {},
	"$schema": {}, "$defs": {}, "definitions": {}, "const": {}, "$ref": {},
	"additionalProperties": {}, "propertyNames": {}, "patternProperties": {},
	"anyOf": {}, "oneOf": {}, "allOf": {}, "not": {},
	"dependencies": {}, "dependentSchemas": {}, "dependentRequired": {},
	"title": {}, "if": {}, "then": {}, "else": {}, "contentMediaType": {}, "contentEncoding": {},
	"cornerRadius": {}, "fillColor": {}, "fontFamily": {}, "fontSize": {}, "fontWeight": {},
	"gap": {}, "padding": {}, "strokeColor": {}, "strokeThickness": {}, "textColor": {},
}

func sanitizeGeminiSchema(in map[string]any) map[string]any {
	cleaned := cloneMap(in)
	convertConstToEnum(cleaned)
	convertEnumValuesToStrings(cleaned)
	mergeAllOf(cleaned)
	flattenAnyOfOneOf(cleaned)
	flattenTypeArrays(cleaned)
	removeUnsupportedKeywords(cleaned)
	cleanupRequired(cleaned)
	addPlaceholders(cleaned)
	if len(cleaned) == 0 {
		return map[string]any{"type": "object", "properties": map[string]any{"reason": map[string]any{"type": "string", "description": "Brief explanation of why you are calling this tool"}}, "required": []any{"reason"}}
	}
	return cleaned
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	b, _ := json.Marshal(in)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func removeUnsupportedKeywords(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k := range x {
			if _, ok := unsupportedSchemaConstraints[k]; ok || strings.HasPrefix(k, "x-") {
				delete(x, k)
			}
		}
		for _, child := range x {
			removeUnsupportedKeywords(child)
		}
	case []any:
		for _, child := range x {
			removeUnsupportedKeywords(child)
		}
	}
}

func convertConstToEnum(v any) {
	switch x := v.(type) {
	case map[string]any:
		if c, ok := x["const"]; ok {
			if _, hasEnum := x["enum"]; !hasEnum {
				x["enum"] = []any{c}
			}
			delete(x, "const")
		}
		for _, child := range x {
			convertConstToEnum(child)
		}
	case []any:
		for _, child := range x {
			convertConstToEnum(child)
		}
	}
}

func convertEnumValuesToStrings(v any) {
	switch x := v.(type) {
	case map[string]any:
		if e, ok := x["enum"].([]any); ok {
			for i, item := range e {
				e[i] = fmt.Sprint(item)
			}
			x["enum"] = e
			if _, ok := x["type"]; !ok {
				x["type"] = "string"
			}
		}
		for _, child := range x {
			convertEnumValuesToStrings(child)
		}
	case []any:
		for _, child := range x {
			convertEnumValuesToStrings(child)
		}
	}
}

func mergeAllOf(v any) {
	switch x := v.(type) {
	case map[string]any:
		if raw, ok := x["allOf"].([]any); ok {
			mergedProps := map[string]any{}
			required := []any{}
			seen := map[string]struct{}{}
			for _, item := range raw {
				m, _ := item.(map[string]any)
				if props, ok := m["properties"].(map[string]any); ok {
					for pk, pv := range props {
						mergedProps[pk] = pv
					}
				}
				if reqs, ok := m["required"].([]any); ok {
					for _, r := range reqs {
						rs := fmt.Sprint(r)
						if _, ok := seen[rs]; !ok {
							seen[rs] = struct{}{}
							required = append(required, rs)
						}
					}
				}
			}
			delete(x, "allOf")
			if len(mergedProps) > 0 {
				if props, ok := x["properties"].(map[string]any); ok {
					for pk, pv := range mergedProps {
						props[pk] = pv
					}
					x["properties"] = props
				} else {
					x["properties"] = mergedProps
				}
			}
			if len(required) > 0 {
				x["required"] = required
			}
		}
		for _, child := range x {
			mergeAllOf(child)
		}
	case []any:
		for _, child := range x {
			mergeAllOf(child)
		}
	}
}

func flattenAnyOfOneOf(v any) {
	switch x := v.(type) {
	case map[string]any:
		for _, key := range []string{"anyOf", "oneOf"} {
			if raw, ok := x[key].([]any); ok && len(raw) > 0 {
				selected := selectBestSchema(raw)
				delete(x, key)
				for mk, mv := range selected {
					x[mk] = mv
				}
			}
		}
		for _, child := range x {
			flattenAnyOfOneOf(child)
		}
	case []any:
		for _, child := range x {
			flattenAnyOfOneOf(child)
		}
	}
}

func selectBestSchema(items []any) map[string]any {
	best := map[string]any{}
	bestScore := -1
	for _, item := range items {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		if t, _ := m["type"].(string); t == "null" {
			continue
		}
		score := 0
		if _, ok := m["properties"]; ok || m["type"] == "object" {
			score = 3
		} else if _, ok := m["items"]; ok || m["type"] == "array" {
			score = 2
		} else if _, ok := m["type"]; ok {
			score = 1
		}
		if score > bestScore {
			bestScore = score
			best = m
		}
	}
	return best
}

func flattenTypeArrays(v any) {
	switch x := v.(type) {
	case map[string]any:
		if arr, ok := x["type"].([]any); ok && len(arr) > 0 {
			chosen := "string"
			for _, item := range arr {
				if fmt.Sprint(item) != "null" {
					chosen = fmt.Sprint(item)
					break
				}
			}
			x["type"] = chosen
		}
		for _, child := range x {
			flattenTypeArrays(child)
		}
	case []any:
		for _, child := range x {
			flattenTypeArrays(child)
		}
	}
}

func cleanupRequired(v any) {
	switch x := v.(type) {
	case map[string]any:
		if reqs, ok := x["required"].([]any); ok {
			if props, ok := x["properties"].(map[string]any); ok {
				valid := []any{}
				for _, r := range reqs {
					rs := fmt.Sprint(r)
					if _, ok := props[rs]; ok {
						valid = append(valid, rs)
					}
				}
				if len(valid) == 0 {
					delete(x, "required")
				} else {
					x["required"] = valid
				}
			}
		}
		for _, child := range x {
			cleanupRequired(child)
		}
	case []any:
		for _, child := range x {
			cleanupRequired(child)
		}
	}
}

func addPlaceholders(v any) {
	switch x := v.(type) {
	case map[string]any:
		if typ, _ := x["type"].(string); typ == "object" {
			props, _ := x["properties"].(map[string]any)
			if len(props) == 0 {
				x["properties"] = map[string]any{"reason": map[string]any{"type": "string", "description": "Brief explanation of why you are calling this tool"}}
				x["required"] = []any{"reason"}
			}
		}
		for _, child := range x {
			addPlaceholders(child)
		}
	case []any:
		for _, child := range x {
			addPlaceholders(child)
		}
	}
}

func clampCallID(id string) string {
	if len(id) > 64 {
		return id[:64]
	}
	return id
}

func sanitizeFunctionName(name string) string {
	if name == "" {
		return "_tool"
	}
	var b strings.Builder
	for i, r := range name {
		valid := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r == '.' || r == ':' || r == '-' || (i > 0 && r >= '0' && r <= '9')
		if valid {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "_tool"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "_" + out
	}
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func approxTokens(text string) int {
	if text == "" {
		return 0
	}
	return len(strings.Fields(text)) + len(text)/16
}

func MarshalEventData(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func generateRequestID() string {
	return "agent-" + randomUUIDLike()
}

func generateSessionID() string {
	return randomUUIDLike() + fmt.Sprint(time.Now().UnixMilli())
}

func generateProjectID() string {
	adjectives := []string{"useful", "bright", "swift", "calm", "bold"}
	nouns := []string{"fuze", "wave", "spark", "flow", "core"}
	return fmt.Sprintf("%s-%s-%s", adjectives[int(time.Now().UnixNano())%len(adjectives)], nouns[int(time.Now().UnixNano()/7)%len(nouns)], randomUUIDLike()[:5])
}

func deriveSessionID(email string) string {
	if email == "" {
		return generateSessionID()
	}
	if existing, ok := sessionStore.Load(email); ok {
		return existing.(string)
	}
	generated := generateSessionID()
	sessionStore.Store(email, generated)
	return generated
}

func randomUUIDLike() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	hexstr := hex.EncodeToString(b)
	return fmt.Sprintf("%s-%s-%s-%s-%s", hexstr[0:8], hexstr[8:12], hexstr[12:16], hexstr[16:20], hexstr[20:32])
}
