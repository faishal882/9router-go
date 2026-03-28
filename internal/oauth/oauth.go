package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/faishal/9router-go/internal/store"
)

type Provider struct {
	Name         string
	ClientID     string
	ClientSecret string
	AuthorizeURL string
	TokenURL     string
	UserInfoURL  string
	Scopes       []string
	ExtraParams  map[string]string
	UsePKCE      bool
	FixedPort    int
	CallbackPath string
}

var Providers = map[string]Provider{
	"codex": {
		Name:         "codex",
		ClientID:     "app_EMoamEEZ73f0CkXaXp7hrann",
		AuthorizeURL: "https://auth.openai.com/oauth/authorize",
		TokenURL:     "https://auth.openai.com/oauth/token",
		Scopes:       []string{"openid", "profile", "email", "offline_access"},
		UsePKCE:      true,
		FixedPort:    1455,
		CallbackPath: "/auth/callback",
		ExtraParams: map[string]string{
			"id_token_add_organizations": "true",
			"codex_cli_simplified_flow":  "true",
			"originator":                 "codex_cli_rs",
		},
	},
	"gemini": {
		Name:         "gemini",
		ClientID:     oauthEnv("ROUTERD_GEMINI_CLIENT_ID", ""),
		ClientSecret: oauthEnv("ROUTERD_GEMINI_CLIENT_SECRET", ""),
		AuthorizeURL: "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:     "https://oauth2.googleapis.com/token",
		UserInfoURL:  "https://www.googleapis.com/oauth2/v1/userinfo?alt=json",
		Scopes: []string{
			"https://www.googleapis.com/auth/cloud-platform",
			"https://www.googleapis.com/auth/userinfo.email",
			"https://www.googleapis.com/auth/userinfo.profile",
		},
		CallbackPath: "/oauth/callback",
		ExtraParams: map[string]string{
			"access_type": "offline",
			"prompt":      "consent",
		},
	},
	"antigravity": {
		Name:         "antigravity",
		ClientID:     oauthEnv("ROUTERD_ANTIGRAVITY_CLIENT_ID", ""),
		ClientSecret: oauthEnv("ROUTERD_ANTIGRAVITY_CLIENT_SECRET", ""),
		AuthorizeURL: "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:     "https://oauth2.googleapis.com/token",
		UserInfoURL:  "https://www.googleapis.com/oauth2/v1/userinfo?alt=json",
		Scopes: []string{
			"https://www.googleapis.com/auth/cloud-platform",
			"https://www.googleapis.com/auth/userinfo.email",
			"https://www.googleapis.com/auth/userinfo.profile",
			"https://www.googleapis.com/auth/cclog",
			"https://www.googleapis.com/auth/experimentsandconfigs",
		},
		CallbackPath: "/oauth/callback",
		ExtraParams: map[string]string{
			"access_type": "offline",
			"prompt":      "consent",
		},
	},
}

type LoginResult struct {
	Tokens store.TokenSet
}

func Login(ctx context.Context, providerName string) (*LoginResult, error) {
	p, ok := Providers[providerName]
	if !ok {
		return nil, fmt.Errorf("unsupported provider: %s", providerName)
	}
	if (providerName == "gemini" || providerName == "antigravity") && (p.ClientID == "" || p.ClientSecret == "") {
		return nil, fmt.Errorf("missing OAuth env for %s: set client id/secret env vars", providerName)
	}

	verifier, challenge, err := generatePKCE()
	if err != nil {
		return nil, err
	}
	state, err := randomString(24)
	if err != nil {
		return nil, err
	}

	ln, redirectURL, callbackPath, err := callbackListener(p)
	if err != nil {
		return nil, err
	}
	defer ln.Close()

	resultCh := make(chan *LoginResult, 1)
	errCh := make(chan error, 1)

	mux := http.NewServeMux()
	mux.HandleFunc(callbackPath, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if got := q.Get("state"); got != state {
			http.Error(w, "invalid state", http.StatusBadRequest)
			errCh <- fmt.Errorf("oauth state mismatch")
			return
		}
		code := q.Get("code")
		if code == "" {
			http.Error(w, "missing code", http.StatusBadRequest)
			errCh <- fmt.Errorf("missing oauth code")
			return
		}

		tok, err := exchange(r.Context(), p, code, redirectURL, verifier)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			errCh <- err
			return
		}
		io.WriteString(w, "Login complete. You can close this tab.\n")
		resultCh <- &LoginResult{Tokens: tok}
	})

	srv := &http.Server{Handler: mux}
	go func() {
		_ = srv.Serve(ln)
	}()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	authURL := buildAuthURL(p, redirectURL, state, challenge)
	if err := openBrowser(authURL); err != nil {
		fmt.Printf("Open this URL manually:\n%s\n", authURL)
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-errCh:
		return nil, err
	case res := <-resultCh:
		return res, nil
	}
}

func callbackListener(p Provider) (net.Listener, string, string, error) {
	callbackPath := p.CallbackPath
	if callbackPath == "" {
		callbackPath = "/oauth/callback"
	}
	if p.FixedPort > 0 {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p.FixedPort))
		if err != nil {
			return nil, "", "", err
		}
		host := "127.0.0.1"
		if p.Name == "codex" {
			host = "localhost"
		}
		return ln, fmt.Sprintf("http://%s:%d%s", host, p.FixedPort, callbackPath), callbackPath, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", "", err
	}
	addr := ln.Addr().String()
	return ln, fmt.Sprintf("http://%s%s", addr, callbackPath), callbackPath, nil
}

func buildAuthURL(p Provider, redirectURL, state, challenge string) string {
	q := url.Values{}
	q.Set("client_id", p.ClientID)
	q.Set("response_type", "code")
	q.Set("redirect_uri", redirectURL)
	q.Set("scope", strings.Join(p.Scopes, " "))
	q.Set("state", state)
	if p.UsePKCE {
		q.Set("code_challenge", challenge)
		q.Set("code_challenge_method", "S256")
	}
	for k, v := range p.ExtraParams {
		q.Set(k, v)
	}
	return p.AuthorizeURL + "?" + q.Encode()
}

func exchange(ctx context.Context, p Provider, code, redirectURL, verifier string) (store.TokenSet, error) {
	values := url.Values{}
	values.Set("grant_type", "authorization_code")
	values.Set("client_id", p.ClientID)
	values.Set("code", code)
	values.Set("redirect_uri", redirectURL)
	if p.ClientSecret != "" {
		values.Set("client_secret", p.ClientSecret)
	}
	if p.UsePKCE {
		values.Set("code_verifier", verifier)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.TokenURL, strings.NewReader(values.Encode()))
	if err != nil {
		return store.TokenSet{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return store.TokenSet{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return store.TokenSet{}, fmt.Errorf("token exchange failed: %s", strings.TrimSpace(string(body)))
	}

	var raw struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		TokenType    string `json:"token_type"`
		Scope        string `json:"scope"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return store.TokenSet{}, fmt.Errorf("decode token response: %w", err)
	}

	result := store.TokenSet{
		AccessToken:  raw.AccessToken,
		RefreshToken: raw.RefreshToken,
		IDToken:      raw.IDToken,
		TokenType:    raw.TokenType,
		Scope:        raw.Scope,
	}
	if p.Name == "codex" {
		result.AuthMode = "chatgpt"
		result.AccountID = extractCodexAccountID(raw.AccessToken, raw.IDToken)
	}
	if raw.ExpiresIn > 0 {
		result.Expiry = time.Now().Add(time.Duration(raw.ExpiresIn) * time.Second)
	}
	if p.UserInfoURL != "" && raw.AccessToken != "" {
		email, _ := fetchEmail(ctx, p.UserInfoURL, raw.AccessToken)
		result.Email = email
	}
	if p.Name == "gemini" || p.Name == "antigravity" {
		projectID, _ := fetchGoogleProject(ctx, raw.AccessToken, p.Name == "antigravity")
		result.ProjectID = projectID
	}
	return result, nil
}

func Refresh(ctx context.Context, providerName string, tok store.TokenSet) (store.TokenSet, error) {
	p, ok := Providers[providerName]
	if !ok {
		return store.TokenSet{}, fmt.Errorf("unsupported provider: %s", providerName)
	}
	if tok.RefreshToken == "" {
		return store.TokenSet{}, fmt.Errorf("no refresh token for provider: %s", providerName)
	}
	values := url.Values{}
	values.Set("grant_type", "refresh_token")
	values.Set("refresh_token", tok.RefreshToken)
	values.Set("client_id", p.ClientID)
	if p.ClientSecret != "" {
		values.Set("client_secret", p.ClientSecret)
	}
	if providerName == "codex" {
		values.Set("scope", "openid profile email offline_access")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.TokenURL, strings.NewReader(values.Encode()))
	if err != nil {
		return store.TokenSet{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return store.TokenSet{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return store.TokenSet{}, fmt.Errorf("refresh failed: %s", strings.TrimSpace(string(body)))
	}
	var raw struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		TokenType    string `json:"token_type"`
		Scope        string `json:"scope"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return store.TokenSet{}, err
	}
	out := tok
	if providerName == "codex" && out.AuthMode == "" {
		out.AuthMode = "chatgpt"
	}
	if raw.AccessToken != "" {
		out.AccessToken = raw.AccessToken
	}
	if raw.RefreshToken != "" {
		out.RefreshToken = raw.RefreshToken
	}
	if raw.IDToken != "" {
		out.IDToken = raw.IDToken
	}
	if providerName == "codex" {
		if accountID := extractCodexAccountID(out.AccessToken, out.IDToken); accountID != "" {
			out.AccountID = accountID
		}
	}
	if raw.TokenType != "" {
		out.TokenType = raw.TokenType
	}
	if raw.Scope != "" {
		out.Scope = raw.Scope
	}
	if raw.ExpiresIn > 0 {
		out.Expiry = time.Now().Add(time.Duration(raw.ExpiresIn) * time.Second)
	}
	return out, nil
}

func fetchEmail(ctx context.Context, userInfoURL, accessToken string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userInfoURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("userinfo status %d", resp.StatusCode)
	}
	var data struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return "", err
	}
	return data.Email, nil
}

func fetchGoogleProject(ctx context.Context, accessToken string, antigravity bool) (string, error) {
	payload := map[string]any{}
	if !antigravity {
		metadata := map[string]any{"ideType": 9, "platform": getOAuthPlatformEnum(), "pluginType": 2}
		payload["metadata"] = metadata
		payload["mode"] = 1
	} else {
		payload["metadata"] = map[string]any{"ideType": "IDE_UNSPECIFIED", "platform": "PLATFORM_UNSPECIFIED", "pluginType": "GEMINI"}
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://cloudcode-pa.googleapis.com/v1internal:loadCodeAssist", strings.NewReader(string(b)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "google-api-nodejs-client/9.15.1")
	req.Header.Set("X-Goog-Api-Client", "google-cloud-sdk vscode_cloudshelleditor/0.1")
	if antigravity {
		req.Header.Set("Client-Metadata", `{"ideType":"IDE_UNSPECIFIED","platform":"PLATFORM_UNSPECIFIED","pluginType":"GEMINI"}`)
		req.Header.Set("x-request-source", "local")
	} else {
		req.Header.Set("Client-Metadata", fmt.Sprintf(`{"ideType":9,"platform":%d,"pluginType":2}`, getOAuthPlatformEnum()))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("loadCodeAssist status %d", resp.StatusCode)
	}
	var data struct {
		Project any `json:"cloudaicompanionProject"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return "", err
	}
	switch v := data.Project.(type) {
	case string:
		return v, nil
	case map[string]any:
		if id, _ := v["id"].(string); id != "" {
			return id, nil
		}
	}
	return "", nil
}

func generatePKCE() (verifier string, challenge string, err error) {
	verifier, err = randomString(64)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func randomString(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf)[:n], nil
}

func getOAuthPlatformEnum() int {
	switch runtime.GOOS {
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return 2
		}
		return 1
	case "linux":
		if runtime.GOARCH == "arm64" {
			return 4
		}
		return 3
	case "windows":
		return 5
	default:
		return 0
	}
}

func oauthEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func extractCodexAccountID(accessToken, idToken string) string {
	for _, tok := range []string{accessToken, idToken} {
		if tok == "" {
			continue
		}
		parts := strings.Split(tok, ".")
		if len(parts) < 2 {
			continue
		}
		payload, err := base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			continue
		}
		var data map[string]any
		if err := json.Unmarshal(payload, &data); err != nil {
			continue
		}
		if accountID := digString(data, "https://api.openai.com/auth", "chatgpt_account_id"); accountID != "" {
			return accountID
		}
		if accountID := digString(data, "https://api.openai.com/auth", "chatgpt_account_user_id"); accountID != "" {
			return accountID
		}
		if accountID := digString(data, "account_id"); accountID != "" {
			return accountID
		}
	}
	return ""
}

func digString(m map[string]any, keys ...string) string {
	var cur any = m
	for _, key := range keys {
		next, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur, ok = next[key]
		if !ok {
			return ""
		}
	}
	s, _ := cur.(string)
	return s
}

func openBrowser(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}
