package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

var _ core.AgentStore = (*Store)(nil)

// --- agents -----------------------------------------------------------------------

// CreateAgent implements core.AgentStore.
func (s *Store) CreateAgent(ctx context.Context, a core.Agent) error {
	body, err := agentBody(a)
	if err != nil {
		return err
	}
	if _, err := s.GetAgentByName(ctx, a.Name); err == nil {
		return core.Errorf(core.CodeAlreadyExists, "an agent named %q exists", a.Name)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO agents (id, name, body) VALUES (?, ?, ?)`, a.ID, a.Name, body); err != nil {
		return fmt.Errorf("create agent: %w", err)
	}
	return nil
}

func agentBody(a core.Agent) (string, error) {
	a.Credential, a.LastSessionAt = nil, time.Time{}
	b, err := json.Marshal(a)
	if err != nil {
		return "", fmt.Errorf("encode agent: %w", err)
	}
	return string(b), nil
}

// UpdateAgent implements core.AgentStore (description, template, statements).
func (s *Store) UpdateAgent(ctx context.Context, a core.Agent) error {
	body, err := agentBody(a)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE agents SET body = ? WHERE id = ? AND deleted_at IS NULL`, body, a.ID)
	if err != nil {
		return fmt.Errorf("update agent: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.Errorf(core.CodeNotFound, "agent %q not found", a.Name)
	}
	return nil
}

func (s *Store) scanAgent(ctx context.Context, where string, arg any) (*core.Agent, error) {
	var body string
	err := s.db.QueryRowContext(ctx, `SELECT body FROM agents WHERE `+where+` AND deleted_at IS NULL`, arg).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.Errorf(core.CodeNotFound, "agent %v not found", arg)
	}
	if err != nil {
		return nil, fmt.Errorf("get agent: %w", err)
	}
	var a core.Agent
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		return nil, fmt.Errorf("decode agent: %w", err)
	}
	if err := s.fillAgent(ctx, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// fillAgent adds the current credential and the last session time.
func (s *Store) fillAgent(ctx context.Context, a *core.Agent) error {
	var c core.AgentCredential
	var created, expires, used sql.NullString
	var ip sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, created_at, expires_at, last_used_at, last_used_ip FROM agent_credentials
		WHERE agent_id = ? AND revoked_at IS NULL ORDER BY created_at DESC LIMIT 1`, a.ID).Scan(&c.ID, &created, &expires, &used, &ip)
	switch {
	case err == nil:
		c.AgentID, c.CreatedAt, c.ExpiresAt, c.LastUsedAt, c.LastUsedIP = a.ID, parseTS(created), parseTS(expires), parseTS(used), ip.String
		a.Credential = &c
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("agent credential: %w", err)
	}
	var last sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(created_at) FROM agent_sessions WHERE agent_id = ?`, a.ID).Scan(&last); err != nil {
		return fmt.Errorf("agent sessions: %w", err)
	}
	a.LastSessionAt = parseTS(last)
	return nil
}

// GetAgent implements core.AgentStore.
func (s *Store) GetAgent(ctx context.Context, id string) (*core.Agent, error) {
	return s.scanAgent(ctx, "id = ?", id)
}

// GetAgentByName implements core.AgentStore.
func (s *Store) GetAgentByName(ctx context.Context, name string) (*core.Agent, error) {
	return s.scanAgent(ctx, "name = ?", name)
}

// ListAgents implements core.AgentStore (by name).
func (s *Store) ListAgents(ctx context.Context) ([]core.Agent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT body FROM agents WHERE deleted_at IS NULL ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	var out []core.Agent
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			rows.Close()
			return nil, fmt.Errorf("list agents: %w", err)
		}
		var a core.Agent
		if err := json.Unmarshal([]byte(body), &a); err != nil {
			rows.Close()
			return nil, fmt.Errorf("decode agent: %w", err)
		}
		out = append(out, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := s.fillAgent(ctx, &out[i]); err != nil {
			return nil, err
		}
	}
	if out == nil {
		out = []core.Agent{}
	}
	return out, nil
}

// DeleteAgent implements core.AgentStore: the agent, its credentials and
// all its sessions end in one transaction.
func (s *Store) DeleteAgent(ctx context.Context, id string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("delete agent: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE agents SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL`, ts(at), id)
	if err != nil {
		return fmt.Errorf("delete agent: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.Errorf(core.CodeNotFound, "agent %q not found", id)
	}
	for _, q := range []string{
		`UPDATE agent_credentials SET revoked_at = ? WHERE agent_id = ? AND revoked_at IS NULL`,
		`UPDATE agent_sessions SET revoked_at = ? WHERE agent_id = ? AND revoked_at IS NULL`,
	} {
		if _, err := tx.ExecContext(ctx, q, ts(at), id); err != nil {
			return fmt.Errorf("delete agent: %w", err)
		}
	}
	return tx.Commit()
}

// --- credentials -----------------------------------------------------------------

// CreateAgentCredential implements core.AgentStore.
func (s *Store) CreateAgentCredential(ctx context.Context, c core.AgentCredential) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_credentials (id, agent_id, secret_hash, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		c.ID, c.AgentID, c.SecretHash, ts(c.CreatedAt), ts(c.ExpiresAt))
	if err != nil {
		return fmt.Errorf("create agent credential: %w", err)
	}
	return nil
}

// GetAgentCredentialByHash implements core.AgentStore.
func (s *Store) GetAgentCredentialByHash(ctx context.Context, hash string) (*core.AgentCredential, error) {
	var c core.AgentCredential
	var created, expires, revoked, used, ip sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, agent_id, secret_hash, created_at, expires_at, revoked_at, last_used_at, last_used_ip
		FROM agent_credentials WHERE secret_hash = ?`, hash).Scan(&c.ID, &c.AgentID, &c.SecretHash, &created, &expires, &revoked, &used, &ip)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.NewError(core.CodeNotFound, "agent credential not found")
	}
	if err != nil {
		return nil, fmt.Errorf("get agent credential: %w", err)
	}
	c.CreatedAt, c.ExpiresAt, c.RevokedAt, c.LastUsedAt, c.LastUsedIP = parseTS(created), parseTS(expires), parseTS(revoked), parseTS(used), ip.String
	return &c, nil
}

// RevokeAgentCredentials implements core.AgentStore: every credential of
// the agent and every session issued from one of them.
func (s *Store) RevokeAgentCredentials(ctx context.Context, agentID string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("revoke agent credentials: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE agent_sessions SET revoked_at = ? WHERE revoked_at IS NULL AND credential_id IN
		(SELECT id FROM agent_credentials WHERE agent_id = ?)`, ts(at), agentID); err != nil {
		return fmt.Errorf("revoke agent sessions: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE agent_credentials SET revoked_at = ? WHERE agent_id = ? AND revoked_at IS NULL`, ts(at), agentID); err != nil {
		return fmt.Errorf("revoke agent credentials: %w", err)
	}
	return tx.Commit()
}

// TouchAgentCredential implements core.AgentStore.
func (s *Store) TouchAgentCredential(ctx context.Context, id string, at time.Time, ip string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE agent_credentials SET last_used_at = ?, last_used_ip = ? WHERE id = ?`, ts(at), nullStr(ip), id)
	return err
}

// --- sessions --------------------------------------------------------------------

// CreateAgentSession implements core.AgentStore.
func (s *Store) CreateAgentSession(ctx context.Context, x core.AgentSession) error {
	var stmts any
	if len(x.Statements) > 0 {
		b, err := json.Marshal(x.Statements)
		if err != nil {
			return fmt.Errorf("encode session statements: %w", err)
		}
		stmts = string(b)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_sessions (id, agent_id, credential_id, delegator_id, secret_hash, statements, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, x.ID, x.AgentID, nullStr(x.CredentialID), nullStr(x.DelegatorID), x.SecretHash, stmts, ts(x.CreatedAt), ts(x.ExpiresAt))
	if err != nil {
		return fmt.Errorf("create agent session: %w", err)
	}
	return nil
}

// GetAgentSessionByHash implements core.AgentStore.
func (s *Store) GetAgentSessionByHash(ctx context.Context, hash string) (*core.AgentSession, error) {
	return s.scanAgentSession(ctx, "secret_hash", hash)
}

// GetAgentSession implements core.AgentStore.
func (s *Store) GetAgentSession(ctx context.Context, id string) (*core.AgentSession, error) {
	return s.scanAgentSession(ctx, "id", id)
}

// scanAgentSession reads the session whose column (id or secret_hash)
// equals arg.
func (s *Store) scanAgentSession(ctx context.Context, column, arg string) (*core.AgentSession, error) {
	var x core.AgentSession
	var cred, deleg, stmts, created, expires, revoked, used sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, agent_id, credential_id, delegator_id, secret_hash, statements, created_at, expires_at, revoked_at, last_used_at
		FROM agent_sessions WHERE `+column+` = ?`, arg).Scan(&x.ID, &x.AgentID, &cred, &deleg, &x.SecretHash, &stmts, &created, &expires, &revoked, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.NewError(core.CodeNotFound, "agent session not found")
	}
	if err != nil {
		return nil, fmt.Errorf("get agent session: %w", err)
	}
	x.CredentialID, x.DelegatorID = cred.String, deleg.String
	x.CreatedAt, x.ExpiresAt, x.RevokedAt, x.LastUsedAt = parseTS(created), parseTS(expires), parseTS(revoked), parseTS(used)
	if stmts.Valid && stmts.String != "" {
		if err := json.Unmarshal([]byte(stmts.String), &x.Statements); err != nil {
			return nil, fmt.Errorf("decode session statements: %w", err)
		}
	}
	return &x, nil
}

// TouchAgentSession implements core.AgentStore.
func (s *Store) TouchAgentSession(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE agent_sessions SET last_used_at = ? WHERE id = ?`, ts(at), id)
	return err
}
