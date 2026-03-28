package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type TokenSet struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	IDToken      string    `json:"id_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	Expiry       time.Time `json:"expiry,omitempty"`
	Email        string    `json:"email,omitempty"`
	ProjectID    string    `json:"project_id,omitempty"`
	AccountID    string    `json:"account_id,omitempty"`
	AuthMode     string    `json:"auth_mode,omitempty"`
}

type State struct {
	Providers map[string]TokenSet `json:"providers"`
}

type Store struct {
	path string
	db   *sql.DB
}

func New(path string) *Store {
	s := &Store{path: path}
	if err := s.init(); err != nil {
		panic(err)
	}
	return s
}

func (s *Store) init() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("mkdir state dir: %w", err)
	}
	db, err := sql.Open("sqlite", s.path)
	if err != nil {
		return fmt.Errorf("open sqlite: %w", err)
	}
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS provider_tokens (
			provider TEXT PRIMARY KEY,
			access_token TEXT NOT NULL,
			refresh_token TEXT,
			id_token TEXT,
			token_type TEXT,
			scope TEXT,
			expiry TEXT,
			email TEXT,
			project_id TEXT,
			account_id TEXT,
			auth_mode TEXT,
			updated_at TEXT NOT NULL
		);
	`); err != nil {
		_ = db.Close()
		return fmt.Errorf("create schema: %w", err)
	}
	for _, stmt := range []string{
		`ALTER TABLE provider_tokens ADD COLUMN account_id TEXT`,
		`ALTER TABLE provider_tokens ADD COLUMN auth_mode TEXT`,
	} {
		_, _ = db.Exec(stmt)
	}
	s.db = db
	return nil
}

func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func (s *Store) Load() (*State, error) {
	rows, err := s.db.Query(`
		SELECT provider, access_token, refresh_token, id_token, token_type, scope, expiry, email, project_id, account_id, auth_mode
		FROM provider_tokens
		ORDER BY provider
	`)
	if err != nil {
		return nil, fmt.Errorf("query providers: %w", err)
	}
	defer rows.Close()

	st := &State{Providers: map[string]TokenSet{}}
	for rows.Next() {
		var provider string
		var tok TokenSet
		var expiry sql.NullString
		if err := rows.Scan(&provider, &tok.AccessToken, &tok.RefreshToken, &tok.IDToken, &tok.TokenType, &tok.Scope, &expiry, &tok.Email, &tok.ProjectID, &tok.AccountID, &tok.AuthMode); err != nil {
			return nil, fmt.Errorf("scan provider row: %w", err)
		}
		if expiry.Valid && expiry.String != "" {
			if t, err := time.Parse(time.RFC3339Nano, expiry.String); err == nil {
				tok.Expiry = t
			}
		}
		st.Providers[provider] = tok
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate providers: %w", err)
	}
	return st, nil
}

func (s *Store) Save(st *State) error {
	if st == nil {
		st = &State{Providers: map[string]TokenSet{}}
	}
	if st.Providers == nil {
		st.Providers = map[string]TokenSet{}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin save tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM provider_tokens`); err != nil {
		return fmt.Errorf("clear provider tokens: %w", err)
	}
	for provider, tok := range st.Providers {
		if err := upsertTx(tx, provider, tok); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit save tx: %w", err)
	}
	return nil
}

func (s *Store) UpsertProvider(name string, tok TokenSet) error {
	_, err := s.db.Exec(`
		INSERT INTO provider_tokens (
			provider, access_token, refresh_token, id_token, token_type, scope, expiry, email, project_id, account_id, auth_mode, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(provider) DO UPDATE SET
			access_token = excluded.access_token,
			refresh_token = excluded.refresh_token,
			id_token = excluded.id_token,
			token_type = excluded.token_type,
			scope = excluded.scope,
			expiry = excluded.expiry,
			email = excluded.email,
			project_id = excluded.project_id,
			account_id = excluded.account_id,
			auth_mode = excluded.auth_mode,
			updated_at = excluded.updated_at
	`, name, tok.AccessToken, tok.RefreshToken, tok.IDToken, tok.TokenType, tok.Scope, nullableTime(tok.Expiry), tok.Email, tok.ProjectID, tok.AccountID, tok.AuthMode, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("upsert provider %s: %w", name, err)
	}
	return nil
}

func upsertTx(tx *sql.Tx, name string, tok TokenSet) error {
	_, err := tx.Exec(`
		INSERT INTO provider_tokens (
			provider, access_token, refresh_token, id_token, token_type, scope, expiry, email, project_id, account_id, auth_mode, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, name, tok.AccessToken, tok.RefreshToken, tok.IDToken, tok.TokenType, tok.Scope, nullableTime(tok.Expiry), tok.Email, tok.ProjectID, tok.AccountID, tok.AuthMode, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("insert provider %s: %w", name, err)
	}
	return nil
}

func (s *Store) Provider(name string) (TokenSet, bool, error) {
	var tok TokenSet
	var expiry sql.NullString
	err := s.db.QueryRow(`
		SELECT access_token, refresh_token, id_token, token_type, scope, expiry, email, project_id, account_id, auth_mode
		FROM provider_tokens WHERE provider = ?
	`, name).Scan(&tok.AccessToken, &tok.RefreshToken, &tok.IDToken, &tok.TokenType, &tok.Scope, &expiry, &tok.Email, &tok.ProjectID, &tok.AccountID, &tok.AuthMode)
	if err == sql.ErrNoRows {
		return TokenSet{}, false, nil
	}
	if err != nil {
		return TokenSet{}, false, fmt.Errorf("query provider %s: %w", name, err)
	}
	if expiry.Valid && expiry.String != "" {
		if t, err := time.Parse(time.RFC3339Nano, expiry.String); err == nil {
			tok.Expiry = t
		}
	}
	return tok, true, nil
}

func (s *Store) ExportJSON() ([]byte, error) {
	st, err := s.Load()
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(st, "", "  ")
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}
