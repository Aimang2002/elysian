package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// --- users ------------------------------------------------------------------

// CreateUser implements core.UserStore.
func (s *Store) CreateUser(ctx context.Context, u core.User) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO users(id, username, password_hash, role, disabled, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
		u.ID, u.Username, u.PasswordHash, string(u.Role), boolInt(u.Disabled), ts(u.CreatedAt), ts(u.UpdatedAt))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return core.Errorf(core.CodeAlreadyExists, "user %q already exists", u.Username)
		}
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) scanUser(row *sql.Row) (*core.User, error) {
	var u core.User
	var role string
	var disabled int
	var created, updated sql.NullString
	if err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &role, &disabled, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, core.NewError(core.CodeNotFound, "user not found")
		}
		return nil, fmt.Errorf("read user: %w", err)
	}
	u.Role, u.Disabled, u.CreatedAt, u.UpdatedAt = core.Role(role), disabled != 0, parseTS(created), parseTS(updated)
	return &u, nil
}

const userCols = `id, username, password_hash, role, disabled, created_at, updated_at`

// GetUser implements core.UserStore.
func (s *Store) GetUser(ctx context.Context, id string) (*core.User, error) {
	return s.scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
}

// GetUserByName implements core.UserStore.
func (s *Store) GetUserByName(ctx context.Context, username string) (*core.User, error) {
	return s.scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE username = ?`, username))
}

// FirstAdmin implements core.UserStore.
func (s *Store) FirstAdmin(ctx context.Context) (*core.User, error) {
	return s.scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE role = 'admin' AND disabled = 0 ORDER BY created_at, id LIMIT 1`))
}

// UpdateUserPassword implements core.UserStore.
func (s *Store) UpdateUserPassword(ctx context.Context, id, hash string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, hash, ts(s.clock.Now()), id)
	if err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.NewError(core.CodeNotFound, "user not found")
	}
	return nil
}

// CountUsers implements core.UserStore.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return n, nil
}

// --- sessions ---------------------------------------------------------------

// CreateSession implements core.SessionStore.
func (s *Store) CreateSession(ctx context.Context, x core.Session) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions(id_hash, user_id, csrf_hash, source, created_at, expires_at, last_seen_at) VALUES (?,?,?,?,?,?,?)`,
		x.IDHash, x.UserID, x.CSRFHash, nullStr(x.Source), ts(x.CreatedAt), ts(x.ExpiresAt), ts(x.LastSeenAt))
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

// GetSession implements core.SessionStore.
func (s *Store) GetSession(ctx context.Context, idHash string) (*core.Session, error) {
	var x core.Session
	var src, created, expires, seen sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id_hash, user_id, csrf_hash, source, created_at, expires_at, last_seen_at FROM sessions WHERE id_hash = ?`, idHash).
		Scan(&x.IDHash, &x.UserID, &x.CSRFHash, &src, &created, &expires, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.NewError(core.CodeNotFound, "session not found")
	}
	if err != nil {
		return nil, fmt.Errorf("read session: %w", err)
	}
	x.Source, x.CreatedAt, x.ExpiresAt, x.LastSeenAt = src.String, parseTS(created), parseTS(expires), parseTS(seen)
	return &x, nil
}

// TouchSession implements core.SessionStore.
func (s *Store) TouchSession(ctx context.Context, idHash string, at time.Time) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id_hash = ?`, ts(at), idHash); err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	return nil
}

// DeleteSession implements core.SessionStore.
func (s *Store) DeleteSession(ctx context.Context, idHash string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, idHash); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// DeleteUserSessions implements core.SessionStore.
func (s *Store) DeleteUserSessions(ctx context.Context, userID string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete sessions: %w", err)
	}
	return nil
}

// DeleteExpiredSessions implements core.SessionStore.
func (s *Store) DeleteExpiredSessions(ctx context.Context, now time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, ts(now)); err != nil {
		return fmt.Errorf("delete expired sessions: %w", err)
	}
	return nil
}

// --- tokens -----------------------------------------------------------------

// CreateToken implements core.TokenStore.
func (s *Store) CreateToken(ctx context.Context, t core.Token) error {
	scopes, err := json.Marshal(t.Scopes)
	if err != nil {
		return fmt.Errorf("encode scopes: %w", err)
	}
	stmts, err := json.Marshal(t.Statements)
	if err != nil {
		return fmt.Errorf("encode statements: %w", err)
	}
	if t.Statements == nil {
		stmts = nil
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO tokens(id, name, kind, secret_hash, scopes, tier, created_by, created_at, expires_at, last_used_at, revoked_at,
		statements, template, format, last_used_ip)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.ID, t.Name, string(t.Kind), t.SecretHash, string(scopes), nullStr(t.Tier), nullStr(t.CreatedBy),
		ts(t.CreatedAt), ts(t.ExpiresAt), ts(t.LastUsedAt), ts(t.RevokedAt), nullStr(string(stmts)), nullStr(t.Template), nullStr(t.Format), nullStr(t.LastUsedIP))
	if err != nil {
		return fmt.Errorf("create token: %w", err)
	}
	return nil
}

const tokenCols = `id, name, kind, secret_hash, scopes, tier, created_by, created_at, expires_at, last_used_at, revoked_at, statements, template, format, last_used_ip`

type scanner interface{ Scan(...any) error }

func scanToken(r scanner) (*core.Token, error) {
	var t core.Token
	var kind, scopes string
	var tier, by, created, expires, used, revoked, stmts, tmpl, format, ip sql.NullString
	if err := r.Scan(&t.ID, &t.Name, &kind, &t.SecretHash, &scopes, &tier, &by, &created, &expires, &used, &revoked, &stmts, &tmpl, &format, &ip); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, core.NewError(core.CodeNotFound, "token not found")
		}
		return nil, fmt.Errorf("read token: %w", err)
	}
	t.Kind, t.Tier, t.CreatedBy = core.TokenKind(kind), tier.String, by.String
	t.CreatedAt, t.ExpiresAt, t.LastUsedAt, t.RevokedAt = parseTS(created), parseTS(expires), parseTS(used), parseTS(revoked)
	_ = json.Unmarshal([]byte(scopes), &t.Scopes)
	if stmts.String != "" {
		_ = json.Unmarshal([]byte(stmts.String), &t.Statements)
	}
	t.Template, t.Format, t.LastUsedIP = tmpl.String, format.String, ip.String
	if t.Format == "" {
		t.Format = core.TokenFormatLegacy
	}
	return &t, nil
}

// GetToken implements core.TokenStore.
func (s *Store) GetToken(ctx context.Context, id string) (*core.Token, error) {
	return scanToken(s.db.QueryRowContext(ctx, `SELECT `+tokenCols+` FROM tokens WHERE id = ?`, id))
}

// GetTokenByHash implements core.TokenStore.
func (s *Store) GetTokenByHash(ctx context.Context, secretHash string) (*core.Token, error) {
	return scanToken(s.db.QueryRowContext(ctx, `SELECT `+tokenCols+` FROM tokens WHERE secret_hash = ?`, secretHash))
}

// ListTokens implements core.TokenStore.
func (s *Store) ListTokens(ctx context.Context) ([]core.Token, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+tokenCols+` FROM tokens ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	defer rows.Close()
	var out []core.Token
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// RevokeToken implements core.TokenStore.
func (s *Store) RevokeToken(ctx context.Context, id string, at time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?`, ts(at), id)
	if err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.NewError(core.CodeNotFound, "token not found")
	}
	return nil
}

// TouchToken implements core.TokenStore.
func (s *Store) TouchToken(ctx context.Context, id string, at time.Time, ip string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ?, last_used_ip = ? WHERE id = ?`, ts(at), nullStr(ip), id); err != nil {
		return fmt.Errorf("touch token: %w", err)
	}
	return nil
}

// SetTokenGrant implements core.TokenStore.
func (s *Store) SetTokenGrant(ctx context.Context, id string, statements []core.Statement, template string) error {
	b, err := json.Marshal(statements)
	if err != nil {
		return fmt.Errorf("encode statements: %w", err)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE tokens SET statements = ?, template = ? WHERE id = ?`, string(b), nullStr(template), id)
	if err != nil {
		return fmt.Errorf("set token grant: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.NewError(core.CodeNotFound, "token not found")
	}
	return nil
}
