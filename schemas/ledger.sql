PRAGMA journal_mode=WAL;
PRAGMA foreign_keys=ON;
PRAGMA synchronous=FULL;

CREATE TABLE products (
  product_id TEXT PRIMARY KEY, profile TEXT NOT NULL,
  deploy_policy TEXT NOT NULL CHECK (deploy_policy IN ('open','signed','approved')),
  frozen INTEGER NOT NULL DEFAULT 0 CHECK (frozen IN (0,1)),
  active_release_id TEXT REFERENCES releases(release_id), created_at TEXT NOT NULL
);
CREATE TABLE releases (
  release_id TEXT PRIMARY KEY, product_id TEXT NOT NULL REFERENCES products(product_id),
  version TEXT NOT NULL, image_digest TEXT NOT NULL, manifest_hash TEXT NOT NULL,
  manifest_json TEXT NOT NULL CHECK (json_valid(manifest_json)),
  signer_id TEXT, schema_version INTEGER, created_at TEXT NOT NULL,
  UNIQUE (product_id, version)
);
CREATE TRIGGER releases_immutable BEFORE UPDATE ON releases BEGIN SELECT RAISE(ABORT,'immutable'); END;
CREATE TABLE plans (
  plan_id TEXT PRIMARY KEY, release_id TEXT NOT NULL REFERENCES releases(release_id),
  plan_hash TEXT NOT NULL, plan_json TEXT NOT NULL CHECK (json_valid(plan_json)),
  expires_at TEXT NOT NULL, created_at TEXT NOT NULL
);
CREATE TABLE approvals (
  approval_id TEXT PRIMARY KEY, plan_id TEXT NOT NULL REFERENCES plans(plan_id),
  credential_id TEXT NOT NULL, signature BLOB NOT NULL,
  expires_at TEXT NOT NULL, used_at TEXT
);
CREATE TABLE operations (
  operation_id TEXT PRIMARY KEY, product_id TEXT NOT NULL REFERENCES products(product_id),
  plan_id TEXT REFERENCES plans(plan_id), kind TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('QUEUED','RUNNING','SUCCEEDED','FAILED_SAFE',
    'ROLLED_BACK','CANCELLED','NEEDS_HUMAN','RESOLVED')),
  step TEXT, actor_id TEXT NOT NULL, idempotency_key TEXT NOT NULL, request_hash TEXT NOT NULL,
  error_json TEXT, started_at TEXT NOT NULL, updated_at TEXT NOT NULL,
  UNIQUE (actor_id, idempotency_key)
);
CREATE UNIQUE INDEX one_active_operation ON operations(product_id)
  WHERE status IN ('QUEUED','RUNNING','NEEDS_HUMAN');
CREATE TABLE operation_journal (
  id INTEGER PRIMARY KEY, operation_id TEXT NOT NULL REFERENCES operations(operation_id),
  step TEXT NOT NULL, phase TEXT NOT NULL CHECK (phase IN ('intent','done','failed')),
  detail_json TEXT, at TEXT NOT NULL
);
CREATE TABLE grants (
  product_id TEXT NOT NULL REFERENCES products(product_id),
  kind TEXT NOT NULL CHECK (kind IN ('domain','port','consume')), value TEXT NOT NULL,
  granted_by TEXT NOT NULL, created_at TEXT NOT NULL, PRIMARY KEY (product_id, kind, value)
);
CREATE UNIQUE INDEX unique_public_resource ON grants(kind, value) WHERE kind IN ('domain','port');
CREATE TABLE secrets (
  ref TEXT NOT NULL, version INTEGER NOT NULL, ciphertext BLOB NOT NULL,
  revoked_at TEXT, created_at TEXT NOT NULL, PRIMARY KEY (ref, version)
);
CREATE TABLE trust_roots (
  credential_id TEXT PRIMARY KEY, kind TEXT NOT NULL CHECK (kind IN ('admin','ci')),
  public_key BLOB NOT NULL, revoked_at TEXT
);
CREATE TABLE backups (
  backup_id TEXT PRIMARY KEY, product_id TEXT NOT NULL REFERENCES products(product_id),
  operation_id TEXT, path TEXT NOT NULL, size_bytes INTEGER NOT NULL, sha256 TEXT NOT NULL,
  verified_at TEXT, restore_tested_at TEXT, offsite_at TEXT, created_at TEXT NOT NULL
);
CREATE TABLE api_keys (
  key_id TEXT PRIMARY KEY, prefix TEXT NOT NULL UNIQUE, hmac BLOB NOT NULL,
  role TEXT NOT NULL CHECK (role IN ('monitor','operator')), logs_read INTEGER NOT NULL DEFAULT 0,
  products_json TEXT NOT NULL, expires_at TEXT NOT NULL, revoked_at TEXT, created_at TEXT NOT NULL
);
CREATE TABLE audit_log (
  seq INTEGER PRIMARY KEY AUTOINCREMENT, actor_id TEXT NOT NULL, key_role TEXT NOT NULL,
  tool_name TEXT NOT NULL, target TEXT, release_version TEXT, manifest_hash TEXT,
  result TEXT NOT NULL, timestamp TEXT NOT NULL, trace_id TEXT NOT NULL,
  prev_hash BLOB NOT NULL, hash BLOB NOT NULL
);
CREATE TRIGGER audit_no_update BEFORE UPDATE ON audit_log BEGIN SELECT RAISE(ABORT,'append-only'); END;
CREATE TRIGGER audit_no_delete BEFORE DELETE ON audit_log BEGIN SELECT RAISE(ABORT,'append-only'); END;
