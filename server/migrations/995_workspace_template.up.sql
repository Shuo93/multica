-- One reusable agent or squad template per row: the .squad package exactly as
-- it was saved or imported, plus the summary columns the template library
-- lists. The package is a snapshot, so source_id keeps its value after the
-- agent or squad it names is deleted.
--
-- No foreign key (repo rule): workspace teardown removes the rows in
-- DeleteWorkspaceLeafData.
CREATE TABLE IF NOT EXISTS workspace_template (
    id               UUID PRIMARY KEY,
    workspace_id     UUID NOT NULL,
    kind             TEXT NOT NULL CHECK (kind IN ('agent', 'squad')),
    name             TEXT NOT NULL,
    description      TEXT NOT NULL DEFAULT '',
    source_type      TEXT NOT NULL CHECK (source_type IN ('agent', 'squad', 'file')),
    source_id        UUID,
    package          BYTEA NOT NULL,
    package_digest   TEXT NOT NULL,
    size_bytes       INTEGER NOT NULL,
    member_count     INTEGER NOT NULL DEFAULT 0,
    skill_count      INTEGER NOT NULL DEFAULT 0,
    applied_count    INTEGER NOT NULL DEFAULT 0,
    last_applied_at  TIMESTAMPTZ,
    created_by       UUID NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
