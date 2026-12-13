package sqlite

// migrations are applied in order; the schema version is PRAGMA
// user_version = len(applied). Never edit a released migration: append a
// new one.
var migrations = []string{
	// 1: initial M0 schema.
	`
CREATE TABLE events (
	id      INTEGER PRIMARY KEY,
	type    TEXT    NOT NULL,
	version INTEGER NOT NULL,
	time    TEXT    NOT NULL,
	unit    TEXT,
	job_id  TEXT,
	actor   TEXT,
	data    TEXT
);
CREATE INDEX events_unit ON events(unit, id);
CREATE INDEX events_type ON events(type, id);

CREATE TABLE jobs (
	id              TEXT PRIMARY KEY,
	action          TEXT NOT NULL,
	state           TEXT NOT NULL,
	principal_kind  TEXT NOT NULL,
	principal_id    TEXT NOT NULL,
	reason          TEXT,
	idempotency_key TEXT,
	created_at      TEXT NOT NULL,
	finished_at     TEXT,
	body            TEXT NOT NULL
);
CREATE INDEX jobs_created ON jobs(created_at);
CREATE INDEX jobs_state ON jobs(state);

CREATE TABLE job_units (
	job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
	unit   TEXT NOT NULL,
	PRIMARY KEY (job_id, unit)
);
CREATE INDEX job_units_unit ON job_units(unit);

CREATE TABLE idempotency_keys (
	principal_id TEXT NOT NULL,
	key          TEXT NOT NULL,
	request_hash TEXT NOT NULL,
	job_id       TEXT NOT NULL,
	expires_at   TEXT NOT NULL,
	PRIMARY KEY (principal_id, key)
);

CREATE TABLE audit (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	time           TEXT NOT NULL,
	principal_kind TEXT NOT NULL,
	principal_id   TEXT NOT NULL,
	principal_name TEXT,
	action         TEXT NOT NULL,
	targets        TEXT,
	reason         TEXT,
	decision       TEXT,
	result         TEXT NOT NULL,
	job_id         TEXT,
	request_id     TEXT,
	details        TEXT
);
CREATE INDEX audit_principal ON audit(principal_id, id);
CREATE INDEX audit_time ON audit(time);

CREATE TABLE users (
	id            TEXT PRIMARY KEY,
	username      TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	role          TEXT NOT NULL,
	disabled      INTEGER NOT NULL DEFAULT 0,
	created_at    TEXT NOT NULL,
	updated_at    TEXT NOT NULL
);

CREATE TABLE sessions (
	id_hash      TEXT PRIMARY KEY,
	user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	csrf_hash    TEXT NOT NULL,
	source       TEXT,
	created_at   TEXT NOT NULL,
	expires_at   TEXT NOT NULL,
	last_seen_at TEXT NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);

CREATE TABLE tokens (
	id           TEXT PRIMARY KEY,
	name         TEXT NOT NULL,
	kind         TEXT NOT NULL,
	secret_hash  TEXT NOT NULL UNIQUE,
	scopes       TEXT NOT NULL,
	tier         TEXT,
	created_by   TEXT,
	created_at   TEXT NOT NULL,
	expires_at   TEXT,
	last_used_at TEXT,
	revoked_at   TEXT
);

CREATE TABLE boots (
	id          TEXT PRIMARY KEY,
	started_at  TEXT NOT NULL,
	detected_at TEXT NOT NULL,
	settled_at  TEXT
);

CREATE TABLE boot_units (
	boot_id  TEXT NOT NULL REFERENCES boots(id) ON DELETE CASCADE,
	unit     TEXT NOT NULL,
	ready_at TEXT,
	outcome  TEXT NOT NULL,
	PRIMARY KEY (boot_id, unit)
);

CREATE TABLE unit_intents (
	unit       TEXT PRIMARY KEY,
	intent     TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
`,
	// 2: M1 boot sessions (simulated flag, boot.start jobs, summary) and
	// per-unit start time and reason.
	`
ALTER TABLE boots ADD COLUMN extra TEXT;
ALTER TABLE boot_units ADD COLUMN started_at TEXT;
ALTER TABLE boot_units ADD COLUMN reason TEXT;
`,
	// 3: M2 discovery ignore list (spec 0003 A9), matched by provider and
	// object name.
	`
CREATE TABLE discovered_ignored (
	provider   TEXT NOT NULL,
	name       TEXT NOT NULL,
	ignored_at TEXT NOT NULL,
	actor      TEXT,
	PRIMARY KEY (provider, name)
);
`,
	// 4: M3 fine-grained tokens (ADR-0014): statements, template, secret
	// format, last client address. Converting old scopes into statements
	// is done (and audited) by the auth service at start-up.
	`
ALTER TABLE tokens ADD COLUMN statements TEXT;
ALTER TABLE tokens ADD COLUMN template TEXT;
ALTER TABLE tokens ADD COLUMN format TEXT;
ALTER TABLE tokens ADD COLUMN last_used_ip TEXT;
`,
	// 5: M4 alerting (SPEC-0006): alerts from firing on (pending ones live
	// in memory), their timelines, silences, and small alerting state
	// (quiet-hours digest, channel results).
	`
CREATE TABLE alerts (
	id          TEXT PRIMARY KEY,
	fingerprint TEXT NOT NULL,
	rule        TEXT NOT NULL,
	unit        TEXT,
	target      TEXT NOT NULL,
	severity    TEXT NOT NULL,
	state       TEXT NOT NULL,
	starts_at   TEXT NOT NULL,
	fired_at    TEXT,
	resolved_at TEXT,
	body        TEXT NOT NULL
);
CREATE INDEX alerts_state ON alerts(state);
CREATE INDEX alerts_fired ON alerts(fired_at);
CREATE INDEX alerts_resolved ON alerts(resolved_at);
CREATE INDEX alerts_fingerprint ON alerts(fingerprint);

CREATE TABLE alert_timeline (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	alert_id TEXT NOT NULL,
	time     TEXT NOT NULL,
	kind     TEXT NOT NULL,
	body     TEXT NOT NULL
);
CREATE INDEX alert_timeline_alert ON alert_timeline(alert_id, id);

CREATE TABLE silences (
	id      TEXT PRIMARY KEY,
	ends_at TEXT NOT NULL,
	body    TEXT NOT NULL
);

CREATE TABLE alert_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`,
	// 6: M5 (SPEC-0007 A1, A2): approval tickets, budget and cooldown
	// usage of statements, and small panel settings (the automation
	// switch).
	`
CREATE TABLE approvals (
	id         TEXT PRIMARY KEY,
	job_id     TEXT NOT NULL,
	state      TEXT NOT NULL,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	body       TEXT NOT NULL
);
CREATE INDEX approvals_state ON approvals(state, created_at);
CREATE INDEX approvals_created ON approvals(created_at);

CREATE TABLE policy_usage (
	id        INTEGER PRIMARY KEY AUTOINCREMENT,
	principal TEXT NOT NULL,
	statement TEXT NOT NULL,
	unit      TEXT NOT NULL DEFAULT '',
	time      TEXT NOT NULL
);
CREATE INDEX policy_usage_time ON policy_usage(time);

CREATE TABLE settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`,
	// 7: M5 batch 2 (SPEC-0007 A3): AI agents, their long-lived
	// credentials and sessions, and the principal chain of audit records
	// ("|kind:id|kind:id|", for filtering by any member).
	`
CREATE TABLE agents (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	deleted_at TEXT,
	body       TEXT NOT NULL
);
CREATE UNIQUE INDEX agents_name ON agents(name) WHERE deleted_at IS NULL;

CREATE TABLE agent_credentials (
	id           TEXT PRIMARY KEY,
	agent_id     TEXT NOT NULL,
	secret_hash  TEXT NOT NULL UNIQUE,
	created_at   TEXT NOT NULL,
	expires_at   TEXT NOT NULL,
	revoked_at   TEXT,
	last_used_at TEXT,
	last_used_ip TEXT
);
CREATE INDEX agent_credentials_agent ON agent_credentials(agent_id);

CREATE TABLE agent_sessions (
	id            TEXT PRIMARY KEY,
	agent_id      TEXT NOT NULL,
	credential_id TEXT,
	delegator_id  TEXT,
	secret_hash   TEXT NOT NULL UNIQUE,
	statements    TEXT,
	created_at    TEXT NOT NULL,
	expires_at    TEXT NOT NULL,
	revoked_at    TEXT,
	last_used_at  TEXT
);
CREATE INDEX agent_sessions_agent ON agent_sessions(agent_id, created_at);
CREATE INDEX agent_sessions_credential ON agent_sessions(credential_id);

ALTER TABLE audit ADD COLUMN chain TEXT;
CREATE INDEX audit_chain ON audit(chain);
`,
	// 8: SPEC-0008: the host sampler's one-minute aggregates (minute =
	// Unix seconds of the start of the minute; data = JSON), kept 7 days.
	`
CREATE TABLE host_minutes (
	minute INTEGER PRIMARY KEY,
	data   TEXT NOT NULL
);
`,
	// 9: SPEC-0019: the host's 10-minute and 1-hour aggregates (step and
	// bucket in seconds; data as in host_minutes) and the units' minutes,
	// both kept as long as retention.metrics.
	`
CREATE TABLE host_rollups (
	step   INTEGER NOT NULL,
	bucket INTEGER NOT NULL,
	data   TEXT    NOT NULL,
	PRIMARY KEY (step, bucket)
) WITHOUT ROWID;

CREATE TABLE unit_minutes (
	unit        TEXT    NOT NULL,
	minute      INTEGER NOT NULL,
	cpu         REAL    NOT NULL,
	cpu_max     REAL    NOT NULL,
	rss         INTEGER NOT NULL,
	rss_max     INTEGER NOT NULL,
	cpu_seconds REAL    NOT NULL,
	procs       INTEGER NOT NULL,
	PRIMARY KEY (unit, minute)
) WITHOUT ROWID;
CREATE INDEX unit_minutes_minute ON unit_minutes(minute);
`,
}
