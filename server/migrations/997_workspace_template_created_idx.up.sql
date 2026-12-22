CREATE INDEX CONCURRENTLY IF NOT EXISTS workspace_template_workspace_created_idx
    ON workspace_template (workspace_id, created_at);
