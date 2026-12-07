-- Preserve the legacy primary fields for real-first routes. A virtual-first
-- route has no direct primary provider or provider model.
CREATE TABLE virtual_models_new (
    id TEXT PRIMARY KEY,
    virtual_group_id TEXT NOT NULL REFERENCES virtual_provider_groups(id) ON DELETE RESTRICT,
    name TEXT NOT NULL,
    target_provider_id TEXT REFERENCES providers(id) ON DELETE RESTRICT,
    target_provider_model_id TEXT REFERENCES provider_models(id) ON DELETE RESTRICT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    routing_mode TEXT NOT NULL DEFAULT 'fixed' CHECK (routing_mode IN ('fixed','ordered_fallback')),
    account_id TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
    CHECK (length(name) BETWEEN 1 AND 255 AND name NOT GLOB '*[^A-Za-z0-9._~/-]*' AND substr(name,1,1) != '/' AND substr(name,-1,1) != '/' AND instr(name, '//') = 0),
    UNIQUE(virtual_group_id, name)
) STRICT;
INSERT INTO virtual_models_new SELECT id,virtual_group_id,name,target_provider_id,target_provider_model_id,created_at,updated_at,routing_mode,account_id FROM virtual_models;
DROP TABLE virtual_models;
ALTER TABLE virtual_models_new RENAME TO virtual_models;
CREATE INDEX virtual_models_account ON virtual_models(account_id, virtual_group_id);

CREATE TABLE virtual_model_targets_new (
    id TEXT PRIMARY KEY,
    virtual_model_id TEXT NOT NULL REFERENCES virtual_models(id) ON DELETE CASCADE,
    provider_model_id TEXT REFERENCES provider_models(id) ON DELETE RESTRICT,
    target_virtual_model_id TEXT REFERENCES virtual_models(id) ON DELETE RESTRICT,
    position INTEGER NOT NULL CHECK (position >= 1),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    account_id TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
    CHECK ((provider_model_id IS NULL) <> (target_virtual_model_id IS NULL)),
    UNIQUE(virtual_model_id, provider_model_id),
    UNIQUE(virtual_model_id, target_virtual_model_id),
    UNIQUE(virtual_model_id, position)
) STRICT;
INSERT INTO virtual_model_targets_new(id,virtual_model_id,provider_model_id,position,enabled,created_at,updated_at,account_id)
SELECT id,virtual_model_id,provider_model_id,position,enabled,created_at,updated_at,account_id FROM virtual_model_targets;
DROP TABLE virtual_model_targets;
ALTER TABLE virtual_model_targets_new RENAME TO virtual_model_targets;
CREATE INDEX virtual_model_targets_account ON virtual_model_targets(account_id, virtual_model_id, enabled, position);
CREATE INDEX virtual_model_targets_child ON virtual_model_targets(account_id, target_virtual_model_id);
