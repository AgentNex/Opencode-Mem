package store

// SchemaVersion is the schema version this binary understands. It is stored in
// SQLite's PRAGMA user_version and must only ever increase.
const SchemaVersion = 2

// schemaSQL is the complete schema: the memory tables, their indexes, the
// FTS5 virtual tables (trigram tokenizer) and the triggers that keep the FTS
// index in sync with the content tables.
const schemaSQL = `
CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,
    project TEXT,
    directory TEXT,
    started_at TEXT,
    ended_at TEXT,
    summary TEXT,
    sync_id TEXT UNIQUE
);

CREATE TABLE IF NOT EXISTS observations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT NOT NULL,
    type TEXT NOT NULL,
    title TEXT NOT NULL,
    content TEXT NOT NULL,
    project TEXT,
    scope TEXT NOT NULL DEFAULT 'project',
    topic_key TEXT,
    normalized_hash TEXT,
    revision_count INTEGER NOT NULL DEFAULT 1,
    duplicate_count INTEGER NOT NULL DEFAULT 1,
    last_seen_at TEXT,
    pinned INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at TEXT NOT NULL DEFAULT (datetime('now')),
    deleted_at TEXT,
    review_after TEXT,
    superseded_by INTEGER,
    sync_id TEXT UNIQUE
);

CREATE TABLE IF NOT EXISTS observation_versions (
    id INTEGER PRIMARY KEY,
    observation_id INTEGER,
    title TEXT,
    content TEXT,
    version INTEGER,
    created_at TEXT
);

CREATE TABLE IF NOT EXISTS user_prompts (
    id INTEGER PRIMARY KEY,
    session_id TEXT,
    content TEXT,
    project TEXT,
    created_at TEXT,
    sync_id TEXT UNIQUE
);

-- sync_mutations is the local monotonic journal every write appends to inside
-- its own transaction. seq orders the stream; acked_at is stamped once a remote
-- has accepted the mutation. sync_chunks records imported chunks for idempotent
-- import, and sync_delete_tombstones keeps deletions from travelling as absence.
CREATE TABLE IF NOT EXISTS sync_mutations (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    entity TEXT NOT NULL,
    entity_key TEXT NOT NULL,
    op TEXT NOT NULL,
    payload TEXT,
    occurred_at TEXT NOT NULL DEFAULT (datetime('now')),
    acked_at TEXT
);

CREATE TABLE IF NOT EXISTS sync_chunks (
    id TEXT PRIMARY KEY,
    sha256 TEXT,
    count INTEGER,
    from_seq INTEGER,
    to_seq INTEGER,
    imported_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS sync_delete_tombstones (
    entity TEXT NOT NULL,
    entity_key TEXT NOT NULL,
    deleted_at TEXT NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (entity, entity_key)
);

-- sync_state is the replication state of one remote: the last outcome, the
-- error that stopped it, when to retry, and how far a pull has already read.
CREATE TABLE IF NOT EXISTS sync_state (
    remote TEXT PRIMARY KEY,
    state TEXT NOT NULL DEFAULT 'idle',
    failures INTEGER NOT NULL DEFAULT 0,
    last_success TEXT,
    last_error TEXT,
    next_retry TEXT,
    pull_cursor INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS memory_relations (
    id INTEGER PRIMARY KEY,
    source_id INTEGER,
    target_id INTEGER,
    relation TEXT,
    confidence REAL,
    judgment_status TEXT DEFAULT 'pending',
    created_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_observations_session ON observations(session_id);
CREATE INDEX IF NOT EXISTS idx_observations_project ON observations(project);
CREATE INDEX IF NOT EXISTS idx_observations_type ON observations(type);
CREATE INDEX IF NOT EXISTS idx_observations_created ON observations(created_at);
CREATE INDEX IF NOT EXISTS idx_observations_topic ON observations(topic_key, project, scope, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_observations_hash ON observations(normalized_hash, project, scope, type, title, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_observations_deleted ON observations(deleted_at);
CREATE INDEX IF NOT EXISTS idx_sync_mutations_pending ON sync_mutations(acked_at, seq);

CREATE VIRTUAL TABLE IF NOT EXISTS observations_fts USING fts5(
    title,
    content,
    type,
    project,
    topic_key,
    tokenize='trigram remove_diacritics 1',
    content='observations',
    content_rowid='id'
);

CREATE VIRTUAL TABLE IF NOT EXISTS prompts_fts USING fts5(
    content,
    project,
    tokenize='trigram remove_diacritics 1',
    content='user_prompts',
    content_rowid='id'
);

CREATE TRIGGER IF NOT EXISTS observations_ai AFTER INSERT ON observations BEGIN
    INSERT INTO observations_fts(rowid, title, content, type, project, topic_key)
    VALUES (new.id, new.title, new.content, new.type, new.project, new.topic_key);
END;

CREATE TRIGGER IF NOT EXISTS observations_ad AFTER DELETE ON observations BEGIN
    INSERT INTO observations_fts(observations_fts, rowid, title, content, type, project, topic_key)
    VALUES ('delete', old.id, old.title, old.content, old.type, old.project, old.topic_key);
END;

CREATE TRIGGER IF NOT EXISTS observations_au AFTER UPDATE ON observations BEGIN
    INSERT INTO observations_fts(observations_fts, rowid, title, content, type, project, topic_key)
    VALUES ('delete', old.id, old.title, old.content, old.type, old.project, old.topic_key);
    INSERT INTO observations_fts(rowid, title, content, type, project, topic_key)
    VALUES (new.id, new.title, new.content, new.type, new.project, new.topic_key);
END;

CREATE TRIGGER IF NOT EXISTS prompts_ai AFTER INSERT ON user_prompts BEGIN
    INSERT INTO prompts_fts(rowid, content, project)
    VALUES (new.id, new.content, new.project);
END;

CREATE TRIGGER IF NOT EXISTS prompts_ad AFTER DELETE ON user_prompts BEGIN
    INSERT INTO prompts_fts(prompts_fts, rowid, content, project)
    VALUES ('delete', old.id, old.content, old.project);
END;

CREATE TRIGGER IF NOT EXISTS prompts_au AFTER UPDATE ON user_prompts BEGIN
    INSERT INTO prompts_fts(prompts_fts, rowid, content, project)
    VALUES ('delete', old.id, old.content, old.project);
    INSERT INTO prompts_fts(rowid, content, project)
    VALUES (new.id, new.content, new.project);
END;
`
