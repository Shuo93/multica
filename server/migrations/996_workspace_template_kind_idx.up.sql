CREATE INDEX CONCURRENTLY IF NOT EXISTS workspace_template_workspace_kind_idx
    ON workspace_template (workspace_id, kind);
