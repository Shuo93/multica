-- name: CreateWorkspaceTemplate :one
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO workspace_template (
    id, workspace_id, kind, name, description, source_type, source_id,
    package, package_digest, size_bytes, member_count, skill_count, created_by
)
SELECT
    @id, @workspace_id, @kind, @name, @description, @source_type, sqlc.narg('source_id')::uuid,
    @package, @package_digest, @size_bytes, @member_count, @skill_count, @created_by
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = @workspace_id FOR KEY SHARE)
RETURNING *;

-- name: ListWorkspaceTemplates :many
-- Summary columns only; the package is read by GetWorkspaceTemplatePackage.
-- id and kind are optional filters, so id selects one template's summary.
SELECT t.id, t.workspace_id, t.kind, t.name, t.description, t.source_type, t.source_id,
       t.size_bytes, t.member_count, t.skill_count, t.applied_count, t.last_applied_at,
       t.created_by, t.created_at, t.updated_at,
       u.name AS created_by_name,
       a.name AS source_agent_name,
       s.name AS source_squad_name
FROM workspace_template t
JOIN "user" u ON u.id = t.created_by
LEFT JOIN agent a ON t.source_type = 'agent' AND a.id = t.source_id
LEFT JOIN squad s ON t.source_type = 'squad' AND s.id = t.source_id
WHERE t.workspace_id = $1
  AND (sqlc.narg('id')::uuid IS NULL OR t.id = sqlc.narg('id'))
  AND (sqlc.narg('kind')::text IS NULL OR t.kind = sqlc.narg('kind'))
ORDER BY t.created_at DESC, t.id DESC;

-- name: GetWorkspaceTemplatePackage :one
SELECT package FROM workspace_template
WHERE id = $1 AND workspace_id = $2;

-- name: UpdateWorkspaceTemplate :execrows
-- The package columns are passed together by a rename, which rewrites the
-- name inside the package.
UPDATE workspace_template SET
    name = COALESCE(sqlc.narg('name'), name),
    description = COALESCE(sqlc.narg('description'), description),
    package = COALESCE(sqlc.narg('package'), package),
    package_digest = COALESCE(sqlc.narg('package_digest'), package_digest),
    size_bytes = COALESCE(sqlc.narg('size_bytes'), size_bytes),
    updated_at = now()
WHERE id = $1 AND workspace_id = $2;

-- name: DeleteWorkspaceTemplate :execrows
DELETE FROM workspace_template
WHERE id = $1 AND workspace_id = $2;

-- name: IncrementWorkspaceTemplateApplied :execrows
UPDATE workspace_template SET
    applied_count = applied_count + 1,
    last_applied_at = now()
WHERE id = $1 AND workspace_id = $2;

-- name: GetActiveAgentName :one
-- The unique index agent_workspace_active_name_unique covers agents of every
-- kind, so a name is taken by any active agent row, not only a user agent.
SELECT name FROM agent
WHERE workspace_id = $1 AND name = $2 AND archived_at IS NULL;
