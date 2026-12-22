package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentconfig"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/squadpack"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	templateKindAgent  = "agent"
	templateKindSquad  = "squad"
	templateSourceFile = "file"

	templateConflictReuse  = "reuse"
	templateConflictRename = "rename"
	templateConflictFail   = "fail"

	templateSkillCreated = "created"
	templateSkillReused  = "reused"
	templateSkillRenamed = "renamed"

	templateSkillBundled = "bundled"
	templateSkillURL     = "url"

	maxTemplatePackageBytes = 16 << 20
	maxTemplateRenameTries  = 50

	qoderRuntimeReason = "applying a template does not support Qoder Cloud runtimes; choose another runtime"
)

type TemplateCreatorResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TemplateSummaryResponse is one template as the library lists it.
type TemplateSummaryResponse struct {
	ID            string                  `json:"id"`
	Kind          string                  `json:"kind"`
	Name          string                  `json:"name"`
	Description   string                  `json:"description"`
	SourceType    string                  `json:"source_type"`
	SourceID      *string                 `json:"source_id"`
	SourceName    *string                 `json:"source_name"`
	MemberCount   int32                   `json:"member_count"`
	SkillCount    int32                   `json:"skill_count"`
	SizeBytes     int32                   `json:"size_bytes"`
	AppliedCount  int32                   `json:"applied_count"`
	CreatedBy     TemplateCreatorResponse `json:"created_by"`
	CreatedAt     string                  `json:"created_at"`
	UpdatedAt     string                  `json:"updated_at"`
	LastAppliedAt *string                 `json:"last_applied_at"`
}

// TemplateDetailResponse is a template summary with the parsed content of its
// package.
type TemplateDetailResponse struct {
	TemplateSummaryResponse
	Preview TemplatePreviewResponse `json:"preview"`
}

// TemplatePreviewMemberResponse is one member of a package in the preview of a
// template. Name is the name the member carries in the package; a human slot
// carries none.
type TemplatePreviewMemberResponse struct {
	Handle       string   `json:"handle"`
	Name         string   `json:"name"`
	Role         string   `json:"role"`
	IsLeader     bool     `json:"is_leader"`
	IsHuman      bool     `json:"is_human"`
	Instructions string   `json:"instructions"`
	SkillRefs    []string `json:"skill_refs"`
	SecretFields []string `json:"secret_fields"`
}

type TemplatePreviewSkillResponse struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
}

type TemplatePreviewResponse struct {
	HandoffMode  string                          `json:"handoff_mode"`
	Instructions string                          `json:"instructions"`
	Members      []TemplatePreviewMemberResponse `json:"members"`
	Skills       []TemplatePreviewSkillResponse  `json:"skills"`
}

// TemplateNotice reports one adjustment a save or an application made. The
// message is an English sentence that the command line prints as it is; params
// holds the values the sentence is about, so an interface can compose the
// sentence in its own language from code and params.
type TemplateNotice struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Params  map[string]any `json:"params"`
}

// TemplateMutationResponse is the body of a save and of an import.
type TemplateMutationResponse struct {
	Template TemplateDetailResponse `json:"template"`
	Notices  []TemplateNotice       `json:"notices"`
}

type CreateTemplateRequest struct {
	Kind        string `json:"kind"`
	SourceID    string `json:"source_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type UpdateTemplateRequest struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

type TemplateBindingInput struct {
	Handle    string `json:"handle"`
	RuntimeID string `json:"runtime_id"`
	Model     string `json:"model"`
}

type ApplyTemplateRequest struct {
	Name              string                 `json:"name"`
	RuntimeID         string                 `json:"runtime_id"`
	Model             string                 `json:"model"`
	Bindings          []TemplateBindingInput `json:"bindings"`
	SkillConflict     string                 `json:"skill_conflict"`
	AgentNameConflict string                 `json:"agent_name_conflict"`
}

type ApplySquadResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ApplyAgentResponse struct {
	Handle string `json:"handle"`
	ID     string `json:"id"`
	Name   string `json:"name"`
}

type ApplySkillResponse struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

// ApplyTemplateResponse reports what an application created. Squad is absent
// for an agent template.
type ApplyTemplateResponse struct {
	Kind    string               `json:"kind"`
	Squad   *ApplySquadResponse  `json:"squad,omitempty"`
	Agents  []ApplyAgentResponse `json:"agents"`
	Skills  []ApplySkillResponse `json:"skills"`
	Notices []TemplateNotice     `json:"notices"`
}

// templateError is a failure of a template request: the HTTP status, the code
// the client reads (empty for the errors without one) and params, the values
// its sentence names.
type templateError struct {
	status  int
	code    string
	message string
	params  map[string]any
}

func (e *templateError) Error() string {
	return fmt.Sprintf("template request failed with %d: %s", e.status, e.message)
}

// templateFail builds the error of a template request. A coded error carries
// params, an empty object when the sentence names no value.
func templateFail(status int, code string, params map[string]any, format string, args ...any) *templateError {
	if params == nil {
		params = map[string]any{}
	}
	return &templateError{status: status, code: code, message: fmt.Sprintf(format, args...), params: params}
}

// templatePackageError maps a package parse failure to 413 for a limit and to
// 400 template_invalid for malformed content.
func templatePackageError(err error) *templateError {
	if errors.Is(err, squadpack.ErrPackageLimit) {
		return templateFail(http.StatusRequestEntityTooLarge, "", nil, "%s.", err)
	}
	return templateFail(http.StatusBadRequest, "template_invalid", nil, "The template package is invalid: %s.", err)
}

// writeTemplateError sends err as the response of a template request. An
// error with a code is sent as error, code and params; one without a code is
// sent as error alone; anything that is not a templateError is a 500.
func writeTemplateError(w http.ResponseWriter, err error) {
	var te *templateError
	if !errors.As(err, &te) {
		writeError(w, http.StatusInternalServerError, "The template request could not be processed.")
		return
	}
	if te.code == "" {
		writeError(w, te.status, te.message)
		return
	}
	writeJSON(w, te.status, map[string]any{"error": te.message, "code": te.code, "params": te.params})
}

func (h *Handler) ListTemplates(w http.ResponseWriter, r *http.Request) {
	_, wsUUID, ok := h.templateWorkspace(w, r)
	if !ok {
		return
	}
	kind := pgtype.Text{}
	switch requested := strings.TrimSpace(r.URL.Query().Get("kind")); requested {
	case "":
	case templateKindAgent, templateKindSquad:
		kind = pgtype.Text{String: requested, Valid: true}
	default:
		writeError(w, http.StatusBadRequest, "kind must be 'agent' or 'squad'")
		return
	}
	rows, err := h.Queries.ListWorkspaceTemplates(r.Context(), db.ListWorkspaceTemplatesParams{WorkspaceID: wsUUID, Kind: kind})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The templates could not be listed.")
		return
	}
	resp := make([]TemplateSummaryResponse, 0, len(rows))
	for _, row := range rows {
		resp = append(resp, templateSummaryResponse(row))
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) GetTemplate(w http.ResponseWriter, r *http.Request) {
	_, wsUUID, ok := h.templateWorkspace(w, r)
	if !ok {
		return
	}
	summary, ok := h.loadTemplateSummary(w, r, wsUUID)
	if !ok {
		return
	}
	parsed, ok := h.loadParsedTemplate(w, r, wsUUID, summary.ID)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, TemplateDetailResponse{
		TemplateSummaryResponse: templateSummaryResponse(summary),
		Preview:                 templatePreview(parsed),
	})
}

func (h *Handler) CreateTemplate(w http.ResponseWriter, r *http.Request) {
	member, wsUUID, ok := h.templateWorkspace(w, r)
	if !ok {
		return
	}
	var req CreateTemplateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "The request body is invalid.")
		return
	}
	sourceID, ok := parseUUIDOrBadRequest(w, req.SourceID, "source_id")
	if !ok {
		return
	}
	if utf8.RuneCountInString(req.Description) > maxAgentDescriptionLength {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("description must be %d characters or fewer", maxAgentDescriptionLength))
		return
	}

	var source templateSource
	switch req.Kind {
	case templateKindSquad:
		source, ok = h.squadTemplateSource(w, r, member, wsUUID, sourceID)
	case templateKindAgent:
		source, ok = h.agentTemplateSource(w, r, member, wsUUID, sourceID)
	default:
		writeError(w, http.StatusBadRequest, "kind must be 'agent' or 'squad'")
		return
	}
	if !ok {
		return
	}
	if source.notices == nil {
		source.notices = []TemplateNotice{}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = source.blueprint.Name
	}
	if name == "" {
		writeError(w, http.StatusBadRequest, "The template name cannot be empty.")
		return
	}
	source.blueprint.Name = name
	if utf8.RuneCountInString(source.blueprint.Description) > squadpack.MaxDescriptionLength {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("The description of the source %s is longer than %d characters, so it cannot be saved as a template.",
			req.Kind, squadpack.MaxDescriptionLength))
		return
	}

	pkg, err := packTemplateZip(source.blueprint, source.presence)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return
	}
	if len(pkg) > maxTemplatePackageBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "The template package exceeds the 16 MiB limit.")
		return
	}
	parsed, err := squadpack.ParseZip(pkg)
	if err != nil {
		writeTemplateError(w, templatePackageError(err))
		return
	}
	created, err := h.Queries.CreateWorkspaceTemplate(r.Context(), db.CreateWorkspaceTemplateParams{
		ID:            dbid.NewV7(),
		WorkspaceID:   wsUUID,
		Kind:          req.Kind,
		Name:          name,
		Description:   req.Description,
		SourceType:    req.Kind,
		SourceID:      sourceID,
		Package:       pkg,
		PackageDigest: packageDigest(pkg),
		SizeBytes:     int32(len(pkg)),
		MemberCount:   int32(templateAgentMembers(parsed)),
		SkillCount:    int32(templateSkillCount(parsed)),
		CreatedBy:     member.UserID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return
	}
	detail, err := h.templateDetail(r.Context(), wsUUID, created.ID, parsed)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return
	}
	writeJSON(w, http.StatusCreated, TemplateMutationResponse{Template: detail, Notices: source.notices})
}

func (h *Handler) ImportTemplate(w http.ResponseWriter, r *http.Request) {
	member, wsUUID, ok := h.templateWorkspace(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTemplatePackageBytes)
	if err := r.ParseMultipartForm(maxTemplatePackageBytes); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "The template package exceeds the 16 MiB limit.")
			return
		}
		writeError(w, http.StatusBadRequest, "The upload is not a valid multipart form.")
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "The template package file is required.")
		return
	}
	defer file.Close()
	pkg, err := io.ReadAll(file)
	if err != nil {
		writeError(w, http.StatusBadRequest, "The uploaded file could not be read.")
		return
	}
	parsed, err := squadpack.ParseZip(pkg)
	if err != nil {
		writeTemplateError(w, templatePackageError(err))
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = parsed.Blueprint.Name
	}
	if name != parsed.Blueprint.Name {
		pkg, err = squadpack.RenamePackage(pkg, name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "The template could not be imported.")
			return
		}
		if parsed, err = squadpack.ParseZip(pkg); err != nil {
			writeError(w, http.StatusInternalServerError, "The template could not be imported.")
			return
		}
	}
	kind := templateKindSquad
	if templateAgentMembers(parsed) == 1 && len(parsed.Blueprint.Members) == 1 {
		kind = templateKindAgent
	}
	created, err := h.Queries.CreateWorkspaceTemplate(r.Context(), db.CreateWorkspaceTemplateParams{
		ID:            dbid.NewV7(),
		WorkspaceID:   wsUUID,
		Kind:          kind,
		Name:          name,
		SourceType:    templateSourceFile,
		Description:   parsed.Blueprint.Description,
		Package:       pkg,
		PackageDigest: packageDigest(pkg),
		SizeBytes:     int32(len(pkg)),
		MemberCount:   int32(templateAgentMembers(parsed)),
		SkillCount:    int32(templateSkillCount(parsed)),
		CreatedBy:     member.UserID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be imported.")
		return
	}
	detail, err := h.templateDetail(r.Context(), wsUUID, created.ID, parsed)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be imported.")
		return
	}
	writeJSON(w, http.StatusCreated, TemplateMutationResponse{Template: detail, Notices: []TemplateNotice{}})
}

func (h *Handler) ExportTemplate(w http.ResponseWriter, r *http.Request) {
	_, wsUUID, ok := h.templateWorkspace(w, r)
	if !ok {
		return
	}
	summary, ok := h.loadTemplateSummary(w, r, wsUUID)
	if !ok {
		return
	}
	pkg, err := h.Queries.GetWorkspaceTemplatePackage(r.Context(), db.GetWorkspaceTemplatePackageParams{ID: summary.ID, WorkspaceID: wsUUID})
	if err != nil {
		writeError(w, http.StatusNotFound, "The template was not found.")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", templateExportDisposition(templateExportFilename(summary.Name)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pkg)
}

func (h *Handler) UpdateTemplate(w http.ResponseWriter, r *http.Request) {
	member, wsUUID, ok := h.templateWorkspace(w, r)
	if !ok {
		return
	}
	summary, ok := h.loadTemplateSummary(w, r, wsUUID)
	if !ok || !h.requireTemplateManager(w, r, member, summary) {
		return
	}
	var req UpdateTemplateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "The request body is invalid.")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		writeError(w, http.StatusBadRequest, "The template name cannot be empty.")
		return
	}
	if req.Description != nil && utf8.RuneCountInString(*req.Description) > maxAgentDescriptionLength {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("description must be %d characters or fewer", maxAgentDescriptionLength))
		return
	}
	name, description := ptrToText(req.Name), ptrToText(req.Description)
	if name.Valid {
		name.String = strings.TrimSpace(name.String)
	}
	params := db.UpdateWorkspaceTemplateParams{
		ID:          summary.ID,
		WorkspaceID: wsUUID,
		Name:        name,
		Description: description,
	}
	if name.Valid && name.String != summary.Name {
		pkg, err := h.Queries.GetWorkspaceTemplatePackage(r.Context(), db.GetWorkspaceTemplatePackageParams{ID: summary.ID, WorkspaceID: wsUUID})
		if err != nil {
			writeError(w, http.StatusNotFound, "The template was not found.")
			return
		}
		if pkg, err = squadpack.RenamePackage(pkg, name.String); err != nil {
			writeError(w, http.StatusInternalServerError, "The template could not be updated.")
			return
		}
		params.Package = pkg
		params.PackageDigest = pgtype.Text{String: packageDigest(pkg), Valid: true}
		params.SizeBytes = pgtype.Int4{Int32: int32(len(pkg)), Valid: true}
	}
	updated, err := h.Queries.UpdateWorkspaceTemplate(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be updated.")
		return
	}
	if updated == 0 {
		writeError(w, http.StatusNotFound, "The template was not found.")
		return
	}
	refreshed, err := h.templateSummary(r.Context(), wsUUID, summary.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be updated.")
		return
	}
	writeJSON(w, http.StatusOK, templateSummaryResponse(refreshed))
}

func (h *Handler) DeleteTemplate(w http.ResponseWriter, r *http.Request) {
	member, wsUUID, ok := h.templateWorkspace(w, r)
	if !ok {
		return
	}
	summary, ok := h.loadTemplateSummary(w, r, wsUUID)
	if !ok || !h.requireTemplateManager(w, r, member, summary) {
		return
	}
	deleted, err := h.Queries.DeleteWorkspaceTemplate(r.Context(), db.DeleteWorkspaceTemplateParams{ID: summary.ID, WorkspaceID: wsUUID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be deleted.")
		return
	}
	if deleted == 0 {
		writeError(w, http.StatusNotFound, "The template was not found.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ApplyTemplate(w http.ResponseWriter, r *http.Request) {
	member, wsUUID, ok := h.templateWorkspace(w, r)
	if !ok {
		return
	}
	summary, ok := h.loadTemplateSummary(w, r, wsUUID)
	if !ok {
		return
	}
	var req ApplyTemplateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "The request body is invalid.")
		return
	}
	result, err := h.applyTemplate(r, member, wsUUID, summary, req)
	if err != nil {
		var te *templateError
		if !errors.As(err, &te) {
			slog.Warn("apply template failed", append(logger.RequestAttrs(r), "error", err, "template_id", uuidToString(summary.ID))...)
			writeError(w, http.StatusInternalServerError, "The template could not be applied.")
			return
		}
		writeTemplateError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

// templateWorkspace resolves the workspace of a template request and checks
// that the caller is a member of it.
func (h *Handler) templateWorkspace(w http.ResponseWriter, r *http.Request) (db.Member, pgtype.UUID, bool) {
	workspaceID := workspaceIDFromURL(r, "workspaceId")
	member, ok := h.requireWorkspaceMember(w, r, workspaceID, "The workspace was not found.")
	if !ok {
		return db.Member{}, pgtype.UUID{}, false
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	return member, wsUUID, ok
}

// loadTemplateSummary reads the template named by the route, or writes 404.
func (h *Handler) loadTemplateSummary(w http.ResponseWriter, r *http.Request, wsUUID pgtype.UUID) (db.ListWorkspaceTemplatesRow, bool) {
	templateID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "template id")
	if !ok {
		return db.ListWorkspaceTemplatesRow{}, false
	}
	summary, err := h.templateSummary(r.Context(), wsUUID, templateID)
	if err != nil {
		writeError(w, http.StatusNotFound, "The template was not found.")
		return db.ListWorkspaceTemplatesRow{}, false
	}
	return summary, true
}

// templateSummary reads the summary columns of one template of the workspace.
func (h *Handler) templateSummary(ctx context.Context, wsUUID, templateID pgtype.UUID) (db.ListWorkspaceTemplatesRow, error) {
	rows, err := h.Queries.ListWorkspaceTemplates(ctx, db.ListWorkspaceTemplatesParams{WorkspaceID: wsUUID, ID: templateID})
	if err != nil {
		return db.ListWorkspaceTemplatesRow{}, err
	}
	if len(rows) != 1 {
		return db.ListWorkspaceTemplatesRow{}, pgx.ErrNoRows
	}
	return rows[0], nil
}

// loadParsedTemplate reads and parses the package of a template, or writes the
// error.
func (h *Handler) loadParsedTemplate(w http.ResponseWriter, r *http.Request, wsUUID, templateID pgtype.UUID) (*squadpack.Parsed, bool) {
	pkg, err := h.Queries.GetWorkspaceTemplatePackage(r.Context(), db.GetWorkspaceTemplatePackageParams{ID: templateID, WorkspaceID: wsUUID})
	if err != nil {
		writeError(w, http.StatusNotFound, "The template was not found.")
		return nil, false
	}
	parsed, err := squadpack.ParseZip(pkg)
	if err != nil {
		writeTemplateError(w, templatePackageError(err))
		return nil, false
	}
	return parsed, true
}

// templateDetail pairs a stored template's summary with the preview of parsed,
// the content its package was read into.
func (h *Handler) templateDetail(ctx context.Context, wsUUID, templateID pgtype.UUID, parsed *squadpack.Parsed) (TemplateDetailResponse, error) {
	summary, err := h.templateSummary(ctx, wsUUID, templateID)
	if err != nil {
		return TemplateDetailResponse{}, err
	}
	return TemplateDetailResponse{TemplateSummaryResponse: templateSummaryResponse(summary), Preview: templatePreview(parsed)}, nil
}

func templateSummaryResponse(row db.ListWorkspaceTemplatesRow) TemplateSummaryResponse {
	sourceName := row.SourceAgentName
	if row.SourceType == templateKindSquad {
		sourceName = row.SourceSquadName
	}
	return TemplateSummaryResponse{
		ID:            uuidToString(row.ID),
		Kind:          row.Kind,
		Name:          row.Name,
		Description:   row.Description,
		SourceType:    row.SourceType,
		SourceID:      uuidToPtr(row.SourceID),
		SourceName:    textToPtr(sourceName),
		MemberCount:   row.MemberCount,
		SkillCount:    row.SkillCount,
		SizeBytes:     row.SizeBytes,
		AppliedCount:  row.AppliedCount,
		CreatedBy:     TemplateCreatorResponse{ID: uuidToString(row.CreatedBy), Name: row.CreatedByName},
		CreatedAt:     timestampToString(row.CreatedAt),
		UpdatedAt:     timestampToString(row.UpdatedAt),
		LastAppliedAt: timestampToPtr(row.LastAppliedAt),
	}
}

// templateAgentMembers counts the agent members of a package.
func templateAgentMembers(parsed *squadpack.Parsed) (count int) {
	for _, m := range parsed.Blueprint.Members {
		if m.Kind == "agent" {
			count++
		}
	}
	return count
}

// templateSkillCount counts the bundled and the referenced skills of a package.
func templateSkillCount(parsed *squadpack.Parsed) int {
	return len(parsed.Blueprint.Skills) + len(parsed.URLSkills)
}

// templatePreview describes the content of a package for display, with the
// portable tokens left as written.
func templatePreview(parsed *squadpack.Parsed) TemplatePreviewResponse {
	bp := parsed.Blueprint
	secretFields := make(map[string][]string, len(parsed.Secrets))
	for _, p := range parsed.Secrets {
		secretFields[p.Handle] = p.SecretFields
	}
	preview := TemplatePreviewResponse{
		HandoffMode:  bp.HandoffMode,
		Instructions: bp.Instructions,
		Members:      make([]TemplatePreviewMemberResponse, 0, len(bp.Members)),
		Skills:       make([]TemplatePreviewSkillResponse, 0, templateSkillCount(parsed)),
	}
	for _, m := range bp.Members {
		refs := m.Skills
		if refs == nil {
			refs = []string{}
		}
		fields := secretFields[m.Handle]
		if fields == nil {
			fields = []string{}
		}
		preview.Members = append(preview.Members, TemplatePreviewMemberResponse{
			Handle:       m.Handle,
			Name:         m.Name,
			Role:         m.Role,
			IsLeader:     m.Leader,
			IsHuman:      m.Kind == "human",
			Instructions: m.Instructions,
			SkillRefs:    refs,
			SecretFields: fields,
		})
	}
	for _, s := range bp.Skills {
		preview.Skills = append(preview.Skills, TemplatePreviewSkillResponse{Name: s.Name, Description: s.Description, Source: templateSkillBundled})
	}
	for _, ref := range parsed.URLSkills {
		preview.Skills = append(preview.Skills, TemplatePreviewSkillResponse{Name: path.Base(strings.TrimRight(ref, "/")), Source: templateSkillURL})
	}
	return preview
}

// requireTemplateManager reports whether the member may rename or delete the
// template: a workspace owner or admin, or the member who created it.
func (h *Handler) requireTemplateManager(w http.ResponseWriter, r *http.Request, member db.Member, summary db.ListWorkspaceTemplatesRow) bool {
	if roleAllowed(member.Role, "owner", "admin") ||
		(summary.CreatedBy == member.UserID && h.requestIsUser(r, summary.CreatedBy)) {
		return true
	}
	writeError(w, http.StatusForbidden, "You do not have permission to change this template.")
	return false
}

// templateSource is the package content a template is saved from.
type templateSource struct {
	blueprint squadpack.Blueprint
	presence  []squadpack.SecretPresence
	notices   []TemplateNotice
}

// squadTemplateSource packages a squad from the members and skills the caller
// may access, the selection ExportSquad applies by default.
func (h *Handler) squadTemplateSource(w http.ResponseWriter, r *http.Request, member db.Member, wsUUID, squadID pgtype.UUID) (templateSource, bool) {
	ctx := r.Context()
	squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{ID: squadID, WorkspaceID: wsUUID})
	if err != nil {
		writeError(w, http.StatusNotFound, "The squad was not found.")
		return templateSource{}, false
	}
	data, err := h.loadSquadExportData(r, member, squad, wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return templateSource{}, false
	}
	if !data.leaderAccessible {
		writeError(w, http.StatusForbidden, "You do not have access to the leader agent of this squad, so the squad cannot be saved as a template.")
		return templateSource{}, false
	}
	if data, err = withNamedSkillLinks(data); err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return templateSource{}, false
	}

	var selected []loadedExportMember
	var agentIDs []string
	var archived []loadedExportMember
	inaccessible := 0
	for _, m := range data.members {
		switch {
		case !m.accessible:
			inaccessible++
		case m.isArchived && !m.isLeader:
			archived = append(archived, m)
		default:
			selected = append(selected, m)
			if m.memberType == "agent" {
				agentIDs = append(agentIDs, m.memberID)
			}
		}
	}
	restricted, err := h.restrictedSkillCount(ctx, wsUUID, data.restrictedSkills, agentIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return templateSource{}, false
	}
	notices := []TemplateNotice{}
	if inaccessible > 0 {
		notices = append(notices, leftOutNotice("member_inaccessible", inaccessible, "squad member"))
	}
	if len(archived) > 0 {
		notices = append(notices, archivedMembersNotice(archived, selected))
	}
	if restricted > 0 {
		notices = append(notices, leftOutNotice("skill_restricted", restricted, "skill"))
	}
	blueprint, err := h.buildSquadBlueprint(ctx, data, selected, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return templateSource{}, false
	}
	presence := make([]squadpack.SecretPresence, 0, len(agentIDs))
	for i, m := range selected {
		if m.memberType == "agent" {
			presence = append(presence, squadpack.SecretPresence{Handle: blueprint.Members[i].Handle, SecretFields: agentSecretFields(*m.agent)})
		}
	}
	return templateSource{blueprint, presence, secretNotices(notices, presence, blueprint.Members)}, true
}

// archivedMembersNotice reports, in one notice, the archived squad members
// that were left out of a template because they are not its leader. handles
// holds the handle the package would give each of them once the selected
// members have theirs, so it differs from theirs; names holds their names.
func archivedMembersNotice(archived, selected []loadedExportMember) TemplateNotice {
	handles := make([]string, 0, len(archived))
	names := make([]string, 0, len(archived))
	used := make(map[string]struct{}, len(selected)+len(archived))
	for _, m := range selected {
		if m.memberType == "agent" {
			squadpack.AllocateSlug(used, m.name, "agent")
		} else {
			squadpack.AllocateSlug(used, strings.TrimSpace(m.role), "member")
		}
	}
	for _, m := range archived {
		handles = append(handles, squadpack.AllocateSlug(used, m.name, "agent"))
		names = append(names, m.name)
	}
	thing, verb, be := "squad members", "were", "they are"
	if len(archived) == 1 {
		thing, verb, be = "squad member", "was", "it is"
	}
	return TemplateNotice{
		Code: "member_archived",
		Message: fmt.Sprintf("The archived %s %s left out of the template because %s not the leader: %s.",
			thing, verb, be, englishList(quoteAll(names))),
		Params: map[string]any{"handles": handles, "names": names},
	}
}

// leftOutNotice reports that count things of one kind were left out of a
// template because the caller has no access to them.
func leftOutNotice(code string, count int, thing string) TemplateNotice {
	message := fmt.Sprintf("%d %ss were left out of the template because you do not have access to them.", count, thing)
	if count == 1 {
		message = fmt.Sprintf("1 %s was left out of the template because you do not have access to it.", thing)
	}
	return TemplateNotice{Code: code, Message: message, Params: map[string]any{"count": count}}
}

// withNamedSkillLinks returns a copy of the export data in which the squad and
// every agent member have the name of the skill as the label of each of their
// skill links. The package built from the copy names each skill by name, so
// applying it restores every skill link.
func withNamedSkillLinks(data *loadedSquadExport) (*loadedSquadExport, error) {
	names := skillNamesByID(data.skillsByID)
	out := *data
	out.squad = data.squad
	out.squad.Instructions = squadpack.NameSkillLinks(data.squad.Instructions, names)
	out.members = make([]loadedExportMember, len(data.members))
	for i, m := range data.members {
		if m.agent != nil {
			agent, err := agentWithNamedSkillLinks(*m.agent, names)
			if err != nil {
				return nil, err
			}
			m.agent = &agent
		}
		out.members[i] = m
	}
	return &out, nil
}

// agentWithNamedSkillLinks returns agent with the label of each skill link in
// its instructions and conversation starters replaced by the name of the
// skill. names maps a skill ID to its name. Conversation starters that cannot
// be read are left as they are, as buildSquadBlueprint leaves them out.
func agentWithNamedSkillLinks(agent db.Agent, names map[string]string) (db.Agent, error) {
	agent.Instructions = squadpack.NameSkillLinks(agent.Instructions, names)
	if len(agent.ConversationStarters) == 0 {
		return agent, nil
	}
	var starters []AgentConversationStarter
	if err := json.Unmarshal(agent.ConversationStarters, &starters); err != nil {
		return agent, nil
	}
	for i := range starters {
		starters[i].Label = squadpack.NameSkillLinks(starters[i].Label, names)
		starters[i].Prompt = squadpack.NameSkillLinks(starters[i].Prompt, names)
	}
	encoded, err := json.Marshal(starters)
	if err != nil {
		return agent, err
	}
	agent.ConversationStarters = encoded
	return agent, nil
}

func skillNamesByID(skills map[string]db.ListSkillSummariesByWorkspaceRow) map[string]string {
	names := make(map[string]string, len(skills))
	for id, skill := range skills {
		names[id] = skill.Name
	}
	return names
}

// agentTemplateSource packages one agent as a single-member squad in direct
// mode. The caller must be allowed to view the agent.
func (h *Handler) agentTemplateSource(w http.ResponseWriter, r *http.Request, member db.Member, wsUUID, agentID pgtype.UUID) (templateSource, bool) {
	ctx := r.Context()
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: agentID, WorkspaceID: wsUUID})
	if err != nil {
		writeError(w, http.StatusNotFound, "The agent was not found in this workspace.")
		return templateSource{}, false
	}
	targets, err := h.Queries.ListAgentInvocationTargetsByAgentIDs(ctx, []pgtype.UUID{agent.ID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return templateSource{}, false
	}
	if !memberAllowedToViewAgent(agent, targets, uuidToString(member.UserID), member.Role) {
		writeError(w, http.StatusForbidden, "You do not have access to this agent, so it cannot be saved as a template.")
		return templateSource{}, false
	}
	viewer, err := h.skillViewerFor(r, wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return templateSource{}, false
	}
	skillRows, err := h.Queries.ListAgentSkillSummaries(ctx, agent.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return templateSource{}, false
	}

	agentIDText := uuidToString(agent.ID)
	memberRow := loadedExportMember{
		key:        memberExportKey("agent", agentIDText),
		memberType: "agent",
		memberID:   agentIDText,
		name:       agent.Name,
		role:       "leader",
		isLeader:   true,
		accessible: true,
		agent:      &agent,
	}
	data := &loadedSquadExport{
		workspaceID: wsUUID,
		squad: db.Squad{
			ID:          agent.ID,
			Name:        agent.Name,
			Description: agent.Description,
			HandoffMode: "direct",
			AvatarUrl:   agent.AvatarUrl,
		},
		skillsByID:      map[string]db.ListSkillSummariesByWorkspaceRow{},
		skillOriginByID: map[string]skillOriginInfo{},
	}
	restricted := 0
	for _, row := range skillRows {
		if !row.Enabled {
			continue
		}
		if !viewer.canViewSkill(skillAccessOfSummary(row.ID, row.CreatedBy, row.Visibility, row.VisibleTo)) {
			restricted++
			continue
		}
		skillID := uuidToString(row.ID)
		data.skillsByID[skillID] = db.ListSkillSummariesByWorkspaceRow{
			ID:          row.ID,
			WorkspaceID: row.WorkspaceID,
			Name:        row.Name,
			Description: row.Description,
			Config:      row.Config,
			CreatedBy:   row.CreatedBy,
			CreatedAt:   row.CreatedAt,
			UpdatedAt:   row.UpdatedAt,
			Visibility:  row.Visibility,
			VisibleTo:   row.VisibleTo,
		}
		data.skillOriginByID[skillID] = extractSkillOrigin(row.Config)
		memberRow.skillIDs = append(memberRow.skillIDs, skillID)
	}
	sort.Slice(memberRow.skillIDs, func(i, j int) bool {
		return data.skillsByID[memberRow.skillIDs[i]].Name < data.skillsByID[memberRow.skillIDs[j]].Name
	})
	if agent, err = agentWithNamedSkillLinks(agent, skillNamesByID(data.skillsByID)); err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return templateSource{}, false
	}
	blueprint, err := h.buildSquadBlueprint(ctx, data, []loadedExportMember{memberRow}, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The template could not be saved.")
		return templateSource{}, false
	}
	notices := []TemplateNotice{}
	if restricted > 0 {
		notices = append(notices, leftOutNotice("skill_restricted", restricted, "skill"))
	}
	presence := []squadpack.SecretPresence{{Handle: blueprint.Members[0].Handle, SecretFields: agentSecretFields(agent)}}
	return templateSource{blueprint, presence, secretNotices(notices, presence, blueprint.Members)}, true
}

// restrictedSkillCount counts the distinct skills among the enabled skills of
// agentIDs that are in restricted.
func (h *Handler) restrictedSkillCount(ctx context.Context, wsUUID pgtype.UUID, restricted map[string]struct{}, agentIDs []string) (int, error) {
	if len(restricted) == 0 || len(agentIDs) == 0 {
		return 0, nil
	}
	rows, err := h.Queries.ListAgentSkillsByWorkspace(ctx, wsUUID)
	if err != nil {
		return 0, err
	}
	agents := make(map[string]struct{}, len(agentIDs))
	for _, id := range agentIDs {
		agents[id] = struct{}{}
	}
	count := 0
	seen := map[string]struct{}{}
	for _, row := range rows {
		_, hidden := restricted[uuidToString(row.ID)]
		if !row.Enabled || !hidden {
			continue
		}
		if _, owned := agents[uuidToString(row.AgentID)]; !owned {
			continue
		}
		if _, dup := seen[row.Name]; dup {
			continue
		}
		seen[row.Name] = struct{}{}
		count++
	}
	return count, nil
}

// secretNotices adds one notice for every packaged agent that had
// secret-bearing fields. members are the members of the package being saved;
// each agent is reported by its handle and by the name it carries there.
func secretNotices(notices []TemplateNotice, presence []squadpack.SecretPresence, members []squadpack.Member) []TemplateNotice {
	names := memberNames(members)
	for _, p := range presence {
		if len(p.SecretFields) == 0 {
			continue
		}
		notices = append(notices, TemplateNotice{
			Code: "secrets_excluded",
			Message: fmt.Sprintf("The source agent %s had %s configured; these settings are not part of the template and must be provided again after it is applied.",
				memberLabel(p.Handle, names[p.Handle]), englishList(p.SecretFields)),
			Params: map[string]any{"handle": p.Handle, "name": names[p.Handle], "fields": p.SecretFields},
		})
	}
	return notices
}

// memberNames maps the handle of each member of a package to its name.
func memberNames(members []squadpack.Member) map[string]string {
	names := make(map[string]string, len(members))
	for _, m := range members {
		names[m.Handle] = m.Name
	}
	return names
}

// memberLabel names a member of a package by its handle and by the name it
// carries there, each in double quotes: "worker" ("Deployer").
func memberLabel(handle, name string) string {
	return fmt.Sprintf("%q (%q)", handle, name)
}

// quoteAll returns each item in double quotes.
func quoteAll(items []string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = fmt.Sprintf("%q", item)
	}
	return out
}

// englishList lists items as an English sentence does: "a", "a and b" or
// "a, b and c".
func englishList(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// packTemplateZip writes a blueprint and its secret-presence record as a
// deterministic ZIP with the entry conventions of squadpack.WriteZip.
func packTemplateZip(bp squadpack.Blueprint, presence []squadpack.SecretPresence) ([]byte, error) {
	entries, err := squadpack.RenderFiles(bp)
	if err != nil {
		return nil, err
	}
	sidecar, err := squadpack.RenderSecretPresence(presence)
	if err != nil {
		return nil, err
	}
	entries = append(entries, squadpack.FileEntry{Path: path.Join(bp.Slug, squadpack.SecretPresenceFile), Content: sidecar})
	return squadpack.ZipEntries(entries)
}

func packageDigest(pkg []byte) string {
	sum := sha256.Sum256(pkg)
	return hex.EncodeToString(sum[:])
}

// templateExportFilename turns a template name into a download file name.
func templateExportFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\";`, r) {
			b.WriteRune('-')
			continue
		}
		b.WriteRune(r)
	}
	filename := strings.TrimSpace(b.String())
	if filename == "" {
		filename = "template"
	}
	return filename + ".squad"
}

// templateExportDisposition builds the Content-Disposition value of a
// download. A name outside ASCII is also given in the encoded form of RFC
// 8187, after the readable one.
func templateExportDisposition(filename string) string {
	disposition := fmt.Sprintf(`attachment; filename="%s"`, filename)
	if utf8.RuneCountInString(filename) != len(filename) {
		encoded := mime.FormatMediaType("attachment", map[string]string{"filename": filename})
		disposition += "; " + strings.TrimPrefix(encoded, "attachment; ")
	}
	return disposition
}

// appliedTemplateAgent is an agent member together with the agent created for
// it.
type appliedTemplateAgent struct {
	member    squadpack.Member
	starters  []AgentConversationStarter
	runtimeID pgtype.UUID
	agent     db.Agent
}

// templateApply carries what the steps of one application share. runtimeOf and
// modelOf are keyed by agent handle, handleOfRuntime names the first member,
// in package order, bound to each runtime, and nameOf maps a handle to the
// name its member carries in the package. skillsByRef is keyed by a
// member's skill reference and skillTokens by the skill name its $token
// carries. importedSkills were stored before the transaction and are removed
// when it fails; createdSkills are every skill the application stored.
type templateApply struct {
	member     db.Member
	wsUUID     pgtype.UUID
	templateID pgtype.UUID
	kind       string
	notices    []TemplateNotice

	runtimeOf       map[string]pgtype.UUID
	modelOf         map[string]string
	handleOfRuntime map[pgtype.UUID]string
	nameOf          map[string]string
	runtimes        map[pgtype.UUID]db.AgentRuntime

	skillsByRef    map[string]squadpack.LinkTarget
	skillTokens    map[string]squadpack.LinkTarget
	skillResults   []ApplySkillResponse
	importedSkills []SkillResponse
	createdSkills  []SkillResponse

	roster map[string]squadpack.LinkTarget
	agents []appliedTemplateAgent
	squad  *db.Squad
}

// applyTemplate creates the skills, agents and squad of a template. The
// runtimes are checked first, so an application on a Qoder Cloud runtime is
// refused before anything is written. Skills referenced by URL are imported
// before the transaction and recorded, so a failure can remove them again;
// everything else is written in one transaction that is rolled back whole on
// failure.
func (h *Handler) applyTemplate(r *http.Request, member db.Member, wsUUID pgtype.UUID, summary db.ListWorkspaceTemplatesRow, req ApplyTemplateRequest) (*ApplyTemplateResponse, error) {
	ctx := r.Context()
	skillStrategy, err := templateConflictStrategy(req.SkillConflict, templateConflictReuse, "skill_conflict", templateConflictReuse, templateConflictRename, templateConflictFail)
	if err != nil {
		return nil, err
	}
	nameStrategy, err := templateConflictStrategy(req.AgentNameConflict, templateConflictRename, "agent_name_conflict", templateConflictRename, templateConflictFail)
	if err != nil {
		return nil, err
	}
	pkg, err := h.Queries.GetWorkspaceTemplatePackage(ctx, db.GetWorkspaceTemplatePackageParams{ID: summary.ID, WorkspaceID: wsUUID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, templateFail(http.StatusNotFound, "", nil, "The template was not found.")
		}
		return nil, err
	}
	parsed, err := squadpack.ParseZip(pkg)
	if err != nil {
		return nil, templatePackageError(err)
	}
	apply, err := planTemplateApply(parsed, summary.Kind, req)
	if err != nil {
		return nil, err
	}
	apply.member, apply.wsUUID, apply.templateID = member, wsUUID, summary.ID
	if err := h.refuseQoderRuntimes(r, apply); err != nil {
		return nil, err
	}

	viewer, err := h.skillViewerFor(r, wsUUID)
	if err != nil {
		return nil, err
	}
	if len(parsed.URLSkills) > 0 {
		importCtx, cancel := context.WithTimeout(ctx, importFetchTimeout)
		defer cancel()
		for _, ref := range parsed.URLSkills {
			if err := h.importReferencedSkill(importCtx, apply, viewer, ref, skillStrategy); err != nil {
				h.deleteCreatedSkills(ctx, wsUUID, apply.importedSkills)
				return nil, err
			}
		}
	}

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		h.deleteCreatedSkills(ctx, wsUUID, apply.importedSkills)
		return nil, err
	}
	defer tx.Rollback(ctx)

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = summary.Name
	}
	if err := h.applyTemplateInTx(ctx, tx, r, apply, parsed, skillStrategy, nameStrategy, viewer, name); err != nil {
		_ = tx.Rollback(ctx)
		h.deleteCreatedSkills(ctx, wsUUID, apply.importedSkills)
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		h.deleteCreatedSkills(ctx, wsUUID, apply.importedSkills)
		return nil, err
	}
	h.announceAppliedTemplate(r, apply)

	result := &ApplyTemplateResponse{
		Kind:    apply.kind,
		Agents:  make([]ApplyAgentResponse, 0, len(apply.agents)),
		Skills:  apply.skillResults,
		Notices: apply.notices,
	}
	if result.Skills == nil {
		result.Skills = []ApplySkillResponse{}
	}
	if result.Notices == nil {
		result.Notices = []TemplateNotice{}
	}
	for _, applied := range apply.agents {
		result.Agents = append(result.Agents, ApplyAgentResponse{Handle: applied.member.Handle, ID: uuidToString(applied.agent.ID), Name: applied.agent.Name})
	}
	if apply.squad != nil {
		result.Squad = &ApplySquadResponse{ID: uuidToString(apply.squad.ID), Name: apply.squad.Name}
	}
	return result, nil
}

func templateConflictStrategy(requested, fallback, field string, allowed ...string) (string, error) {
	if requested == "" {
		return fallback, nil
	}
	if slices.Contains(allowed, requested) {
		return requested, nil
	}
	return "", templateFail(http.StatusBadRequest, "", nil, "%s must be one of: %s", field, strings.Join(allowed, ", "))
}

// planTemplateApply resolves, for every agent member, the runtime and model
// the request binds it to.
func planTemplateApply(parsed *squadpack.Parsed, kind string, req ApplyTemplateRequest) (*templateApply, error) {
	bp := parsed.Blueprint
	bindings := make(map[string]TemplateBindingInput, len(req.Bindings))
	for _, binding := range req.Bindings {
		if !slices.ContainsFunc(bp.Members, func(m squadpack.Member) bool { return m.Kind == "agent" && m.Handle == binding.Handle }) {
			return nil, templateFail(http.StatusBadRequest, "template_invalid", map[string]any{"handle": binding.Handle},
				"The bindings name the handle %q, which is not an agent member of the template.", binding.Handle)
		}
		bindings[binding.Handle] = binding
	}
	apply := &templateApply{
		kind:            kind,
		runtimeOf:       make(map[string]pgtype.UUID, templateAgentMembers(parsed)),
		modelOf:         make(map[string]string, templateAgentMembers(parsed)),
		handleOfRuntime: make(map[pgtype.UUID]string, templateAgentMembers(parsed)),
		nameOf:          memberNames(bp.Members),
		skillsByRef:     make(map[string]squadpack.LinkTarget),
		skillTokens:     make(map[string]squadpack.LinkTarget),
		roster:          make(map[string]squadpack.LinkTarget),
	}
	var missing, missingNames []string
	for _, m := range bp.Members {
		if m.Kind != "agent" {
			continue
		}
		binding := bindings[m.Handle]
		runtimeID, model := req.RuntimeID, req.Model
		if binding.RuntimeID != "" {
			runtimeID = binding.RuntimeID
		}
		if binding.Model != "" {
			model = binding.Model
		}
		if runtimeID == "" {
			missing = append(missing, m.Handle)
			missingNames = append(missingNames, m.Name)
			continue
		}
		id, err := util.ParseUUID(runtimeID)
		if err != nil {
			return nil, templateFail(http.StatusBadRequest, "", nil, "The runtime ID %q is not valid.", runtimeID)
		}
		apply.runtimeOf[m.Handle] = id
		apply.modelOf[m.Handle] = model
		if _, seen := apply.handleOfRuntime[id]; !seen {
			apply.handleOfRuntime[id] = m.Handle
		}
	}
	if len(missing) == 1 {
		return nil, templateFail(http.StatusBadRequest, "runtime_required", map[string]any{"handles": missing, "names": missingNames},
			"A runtime is required for the template member %s.", memberLabel(missing[0], missingNames[0]))
	}
	if len(missing) > 1 {
		labels := make([]string, len(missing))
		for i := range missing {
			labels[i] = memberLabel(missing[i], missingNames[i])
		}
		return nil, templateFail(http.StatusBadRequest, "runtime_required", map[string]any{"handles": missing, "names": missingNames},
			"A runtime is required for the template members %s.", englishList(labels))
	}
	return apply, nil
}

// importReferencedSkill imports the skill a member references by URL and
// settles its name against the workspace. The download is the one behind
// POST /api/skills/import and shares the deadline of ctx with the other
// referenced skills of the application.
func (h *Handler) importReferencedSkill(ctx context.Context, apply *templateApply, viewer skillViewer, ref, strategy string) error {
	imported, err := fetchReferencedSkillForTemplate(ctx, ref)
	if err != nil {
		status, msg := importSkillErrorResponse(ctx, err)
		return templateFail(status, "", nil, "The skill at %s could not be imported: %s", ref, msg)
	}
	name := sanitizeNullBytes(imported.name)
	config := map[string]any{}
	if imported.origin != nil {
		config["origin"] = imported.origin
	}
	files := importedSkillFileRequests(imported)
	target, status, created, err := applyTemplateSkill(ctx, h.Queries, viewer, apply, name, strategy,
		func(name string) (SkillResponse, error) {
			skill, err := h.createImportedSkillWithName(ctx, apply.wsUUID, apply.member.UserID, name, imported, config, files, skillAccess{})
			return skill.SkillResponse, err
		})
	if err != nil {
		return err
	}
	apply.skillsByRef[ref] = target
	apply.noteSkillToken(name, target)
	apply.noteSkill(name, target, status, created)
	if status != templateSkillReused {
		apply.importedSkills = append(apply.importedSkills, created)
	}
	return nil
}

// fetchReferencedSkillForTemplate downloads the skill a member of a template
// references by URL; it is the download of POST /api/skills/import, and tests
// replace it with one that needs no network.
var fetchReferencedSkillForTemplate = fetchReferencedSkill

// fetchReferencedSkill downloads the skill a URL refers to, from the hosts the
// skill import accepts, before the deadline of ctx.
func fetchReferencedSkill(ctx context.Context, rawURL string) (*importedSkill, error) {
	source, normalized, err := detectImportSource(rawURL)
	if err != nil {
		return nil, wrapImportInputError(err)
	}
	httpClient := &http.Client{Timeout: 30 * time.Second}
	switch source {
	case sourceClawHub:
		return fetchFromClawHub(ctx, httpClient, normalized)
	case sourceSkillsSh:
		return fetchFromSkillsSh(ctx, httpClient, normalized)
	default:
		return fetchFromGitHub(ctx, httpClient, normalized)
	}
}

// applyTemplateSkill settles one template skill named name against the
// workspace under strategy: a workspace skill of that name is reused when the
// strategy is reuse and the viewer may see it; otherwise create stores a
// skill, under the next free name when the name is taken.
func applyTemplateSkill(ctx context.Context, q *db.Queries, viewer skillViewer, apply *templateApply, name, strategy string, create func(string) (SkillResponse, error)) (squadpack.LinkTarget, string, SkillResponse, error) {
	existing, found, err := findTemplateSkill(ctx, q, apply.wsUUID, name)
	if err != nil {
		return squadpack.LinkTarget{}, "", SkillResponse{}, err
	}
	if !found {
		created, err := create(name)
		if err != nil {
			return squadpack.LinkTarget{}, "", SkillResponse{}, err
		}
		return squadpack.LinkTarget{ID: created.ID, Name: created.Name}, templateSkillCreated, created, nil
	}
	if strategy == templateConflictFail {
		return squadpack.LinkTarget{}, "", SkillResponse{}, templateFail(http.StatusConflict, "skill_conflict", map[string]any{"name": name},
			"The template's skill %q was not created because a skill with that name already exists in this workspace.", name)
	}
	if strategy == templateConflictReuse && viewer.canViewSkill(skillAccessOf(existing)) {
		return squadpack.LinkTarget{ID: uuidToString(existing.ID), Name: existing.Name}, templateSkillReused, SkillResponse{}, nil
	}
	for suffix := 2; suffix <= maxTemplateRenameTries+1; suffix++ {
		candidate := fmt.Sprintf("%s-%d", name, suffix)
		_, taken, err := findTemplateSkill(ctx, q, apply.wsUUID, candidate)
		if err != nil {
			return squadpack.LinkTarget{}, "", SkillResponse{}, err
		}
		if taken {
			continue
		}
		created, err := create(candidate)
		if err != nil {
			return squadpack.LinkTarget{}, "", SkillResponse{}, err
		}
		return squadpack.LinkTarget{ID: created.ID, Name: created.Name}, templateSkillRenamed, created, nil
	}
	return squadpack.LinkTarget{}, "", SkillResponse{}, fmt.Errorf("no free name for the skill %q after %d tries", name, maxTemplateRenameTries)
}

func findTemplateSkill(ctx context.Context, q *db.Queries, wsUUID pgtype.UUID, name string) (db.Skill, bool, error) {
	skill, err := q.GetSkillByWorkspaceAndName(ctx, db.GetSkillByWorkspaceAndNameParams{WorkspaceID: wsUUID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Skill{}, false, nil
	}
	if err != nil {
		return db.Skill{}, false, err
	}
	return skill, true, nil
}

// noteSkillToken registers target for the skill named name under every name
// its $token can carry: the name itself, and the name without the surrounding
// whitespace and a leading $ or / for each of the three forms its link takes,
// the name alone as the template save writes it and with a leading / or $ as
// the editor writes it. A name that is already registered keeps its skill.
func (a *templateApply) noteSkillToken(name string, target squadpack.LinkTarget) {
	a.skillTokens[name] = target
	for _, label := range []string{name, "/" + name, "$" + name} {
		token := squadpack.SkillTokenName(label)
		_, registered := a.skillTokens[token]
		if token != "" && !registered {
			a.skillTokens[token] = target
		}
	}
}

// noteSkill records the outcome of the skill that was named name and whose
// workspace row is target. created is the response of a skill the application
// stored.
func (a *templateApply) noteSkill(name string, target squadpack.LinkTarget, status string, created SkillResponse) {
	switch status {
	case templateSkillCreated:
		a.createdSkills = append(a.createdSkills, created)
	case templateSkillReused:
		a.notices = append(a.notices, TemplateNotice{
			Code:    "skill_reused",
			Message: fmt.Sprintf("The existing skill %q was reused instead of creating the template's skill of the same name.", target.Name),
			Params:  map[string]any{"name": target.Name},
		})
	case templateSkillRenamed:
		a.createdSkills = append(a.createdSkills, created)
		a.notices = append(a.notices, TemplateNotice{
			Code:    "skill_renamed",
			Message: fmt.Sprintf("The skill %q was created as %q because a skill with that name already exists in this workspace.", name, target.Name),
			Params:  map[string]any{"from": name, "to": target.Name},
		})
	}
	a.skillResults = append(a.skillResults, ApplySkillResponse{Name: target.Name, Status: status})
}

// applyTemplateInTx writes the bundled skills, the agents and the squad of the
// application inside tx, after locking the workspace and the runtimes. name is
// the name the request gives to the squad or the agent.
func (h *Handler) applyTemplateInTx(ctx context.Context, tx pgx.Tx, r *http.Request, apply *templateApply, parsed *squadpack.Parsed, skillStrategy, nameStrategy string, viewer skillViewer, name string) error {
	qtx := h.Queries.WithTx(tx)
	bp := parsed.Blueprint
	if _, err := qtx.LockWorkspaceForChatSessionCreate(ctx, apply.wsUUID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return templateFail(http.StatusNotFound, "", nil, "The workspace was not found.")
		}
		return err
	}
	if err := h.lockTemplateRuntimes(ctx, qtx, r, apply); err != nil {
		return err
	}

	for _, bundled := range bp.Skills {
		files := make([]CreateSkillFileRequest, 0, len(bundled.Files))
		for _, f := range bundled.Files {
			files = append(files, CreateSkillFileRequest{Path: f.Path, Content: f.Content})
		}
		target, status, created, err := applyTemplateSkill(ctx, qtx, viewer, apply, bundled.Name, skillStrategy,
			func(name string) (SkillResponse, error) {
				skill, err := createSkillWithFilesInTx(ctx, qtx, skillCreateInput{
					WorkspaceID:   apply.wsUUID,
					CreatorID:     apply.member.UserID,
					Name:          name,
					Description:   bundled.Description,
					Content:       bundled.Content,
					Files:         files,
					VersionSource: skillVersionSourceImport,
				})
				return skill.SkillResponse, err
			})
		if err != nil {
			return err
		}
		apply.skillsByRef["./skills/"+bundled.Slug] = target
		apply.noteSkillToken(bundled.Name, target)
		apply.noteSkill(bundled.Name, target, status, created)
	}

	existingAvatars, err := qtx.ListActiveAgentAvatars(ctx, apply.wsUUID)
	if err != nil {
		return err
	}
	for _, m := range bp.Members {
		if m.Kind != "agent" {
			apply.notices = append(apply.notices, humanSlotNotice(m))
			continue
		}
		applied, err := h.createTemplateAgent(ctx, qtx, apply, m, name, nameStrategy, existingAvatars)
		if err != nil {
			return err
		}
		existingAvatars = append(existingAvatars, applied.agent.AvatarUrl)
		apply.agents = append(apply.agents, applied)
		apply.roster[m.Handle] = squadpack.LinkTarget{ID: uuidToString(applied.agent.ID), Name: applied.agent.Name}
	}
	for i := range apply.agents {
		if err := rewriteTemplateAgentTokens(ctx, qtx, apply, i); err != nil {
			return err
		}
	}
	for _, presence := range parsed.Secrets {
		apply.notices = append(apply.notices, TemplateNotice{
			Code: "secret_fields_absent",
			Message: fmt.Sprintf("The agent created for the template member %s is missing %s: the template does not carry these settings, so provide them before using the agent.",
				memberLabel(presence.Handle, apply.nameOf[presence.Handle]), englishList(presence.SecretFields)),
			Params: map[string]any{"handle": presence.Handle, "name": apply.nameOf[presence.Handle], "fields": presence.SecretFields},
		})
	}
	if apply.kind == templateKindSquad {
		if err := h.createTemplateSquad(ctx, qtx, r, apply, bp, name); err != nil {
			return err
		}
	}
	return h.recordTemplateApplied(ctx, qtx, r, apply)
}

// humanSlotNotice reports that the human member m of a package was not
// created: applying a template creates agents only. A member without a role
// is reported with the role Member, the one a saved package gives it.
func humanSlotNotice(m squadpack.Member) TemplateNotice {
	role := strings.TrimSpace(m.Role)
	if role == "" {
		role = "Member"
	}
	return TemplateNotice{
		Code:    "human_slot_skipped",
		Message: fmt.Sprintf("The human slot %q (%s) was not created: applying a template creates agents only.", m.Handle, role),
		Params:  map[string]any{"handle": m.Handle, "role": role},
	}
}

// refuseQoderRuntimes refuses the application before anything is written when
// a runtime of this workspace that the caller may use is a Qoder Cloud
// runtime, which applying a template does not support. The other runtime
// rules are checked by lockTemplateRuntimes, which also repeats this one
// under the row locks.
func (h *Handler) refuseQoderRuntimes(r *http.Request, apply *templateApply) error {
	runtimes, err := h.Queries.GetAgentRuntimes(r.Context(), apply.runtimeIDsInOrder())
	if err != nil {
		return err
	}
	qoder := make(map[pgtype.UUID]bool, len(runtimes))
	for _, runtime := range runtimes {
		qoder[runtime.ID] = runtime.WorkspaceID == apply.wsUUID && runtime.Provider == "qoder_cloud" &&
			h.canUseRuntimeForAgent(r, apply.member, runtime)
	}
	for _, id := range apply.runtimeIDsInOrder() {
		if qoder[id] {
			return apply.runtimeNotUsable(apply.handleOfRuntime[id], id, qoderRuntimeReason)
		}
	}
	return nil
}

// runtimeIDsInOrder lists the runtimes the application binds agents to, in
// ascending id order.
func (a *templateApply) runtimeIDsInOrder() []pgtype.UUID {
	return slices.SortedFunc(maps.Keys(a.handleOfRuntime), func(x, y pgtype.UUID) int {
		return strings.Compare(uuidToString(x), uuidToString(y))
	})
}

// lockTemplateRuntimes locks every runtime the application binds agents to, in
// ascending id order, and checks each one under the lock.
func (h *Handler) lockTemplateRuntimes(ctx context.Context, qtx *db.Queries, r *http.Request, apply *templateApply) error {
	runtimeIDs := apply.runtimeIDsInOrder()
	apply.runtimes = make(map[pgtype.UUID]db.AgentRuntime, len(runtimeIDs))
	for _, id := range runtimeIDs {
		runtime, err := qtx.LockAgentRuntimeForAccessChange(ctx, id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err != nil || runtime.WorkspaceID != apply.wsUUID {
			return apply.runtimeNotUsable(apply.handleOfRuntime[id], id, "it is not available in this workspace")
		}
		if !h.canUseRuntimeForAgent(r, apply.member, runtime) {
			return apply.runtimeNotUsable(apply.handleOfRuntime[id], id, "you do not have access to it")
		}
		if runtime.Provider == "qoder_cloud" {
			return apply.runtimeNotUsable(apply.handleOfRuntime[id], id, qoderRuntimeReason)
		}
		apply.runtimes[id] = runtime
	}
	return nil
}

// runtimeNotUsable refuses the runtime runtimeID for the template member with
// the given handle because of reason.
func (a *templateApply) runtimeNotUsable(handle string, runtimeID pgtype.UUID, reason string) *templateError {
	return templateFail(http.StatusForbidden, "runtime_not_usable", map[string]any{"handle": handle, "name": a.nameOf[handle]},
		"The template member %s cannot use the runtime %s because %s.", memberLabel(handle, a.nameOf[handle]), uuidToString(runtimeID), reason)
}

// createTemplateAgent inserts the agent of one member with the instructions
// and starters of the package, and binds the member's skills to it.
func (h *Handler) createTemplateAgent(ctx context.Context, qtx *db.Queries, apply *templateApply, m squadpack.Member, templateName, nameStrategy string, existingAvatars []pgtype.Text) (appliedTemplateAgent, error) {
	applied := appliedTemplateAgent{member: m}
	requested := m.Name
	if apply.kind == templateKindAgent {
		requested = templateName
	}
	name, err := apply.availableAgentName(ctx, qtx, requested, nameStrategy)
	if err != nil {
		return applied, err
	}
	starters, err := normaliseAgentConversationStarters(templateConversationStarters(m.ConversationStarters))
	if err != nil {
		return applied, templateFail(http.StatusBadRequest, "", nil, "The template member %q was not created because its conversation starters are invalid: %s", m.Name, err)
	}
	params, err := h.newAgentParamsWithoutSecrets(apply.wsUUID)
	if err != nil {
		return applied, err
	}
	runtimeID, model := apply.runtimeOf[m.Handle], apply.modelOf[m.Handle]
	startersJSON, err := json.Marshal(starters)
	if err != nil {
		return applied, err
	}
	params.WorkspaceID = apply.wsUUID
	params.Name = name
	params.Description = m.Description
	params.Instructions = m.Instructions
	params.AvatarUrl = templateAvatar(m.Avatar, existingAvatars)
	params.RuntimeMode = apply.runtimes[runtimeID].RuntimeMode
	params.RuntimeConfig = []byte("{}")
	params.RuntimeID = runtimeID
	params.Visibility = "private"
	params.PermissionMode = pgtype.Text{String: "private", Valid: true}
	params.MaxConcurrentTasks = agentconfig.DefaultMaxConcurrentTasks
	params.OwnerID = apply.member.UserID
	params.Model = pgtype.Text{String: model, Valid: model != ""}
	params.ConversationStarters = startersJSON
	agent, err := qtx.CreateAgent(ctx, params)
	if isAgentNameConflict(err) {
		return applied, agentNameConflict(name)
	}
	if err != nil {
		return applied, err
	}
	for _, ref := range m.Skills {
		if err := qtx.AddAgentSkill(ctx, db.AddAgentSkillParams{AgentID: agent.ID, SkillID: parseUUID(apply.skillsByRef[ref].ID)}); err != nil {
			return applied, err
		}
	}
	if name != requested {
		apply.notices = append(apply.notices, TemplateNotice{
			Code:    "agent_renamed",
			Message: fmt.Sprintf("The agent %q was created as %q because an agent with that name already exists in this workspace.", requested, name),
			Params:  map[string]any{"from": requested, "to": name},
		})
	}
	applied.starters, applied.runtimeID, applied.agent = starters, runtimeID, agent
	return applied, nil
}

// agentNameConflict refuses the name of an agent that already exists in the
// workspace.
func agentNameConflict(name string) *templateError {
	return templateFail(http.StatusConflict, "agent_name_conflict", map[string]any{"name": name},
		"The template's agent %q was not created because an agent with that name already exists in this workspace.", name)
}

// availableAgentName returns name when no active agent of the workspace holds
// it. Under the rename strategy the next free numbered variant is returned;
// under fail the name is refused.
func (a *templateApply) availableAgentName(ctx context.Context, q *db.Queries, name, strategy string) (string, error) {
	for suffix := 1; ; suffix++ {
		candidate := name
		if suffix > 1 {
			candidate = fmt.Sprintf("%s-%d", name, suffix)
		}
		_, err := q.GetActiveAgentName(ctx, db.GetActiveAgentNameParams{WorkspaceID: a.wsUUID, Name: candidate})
		if errors.Is(err, pgx.ErrNoRows) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		if strategy == templateConflictFail {
			return "", agentNameConflict(name)
		}
		if suffix > maxTemplateRenameTries {
			return "", fmt.Errorf("no free name for the agent %q after %d tries", name, maxTemplateRenameTries)
		}
	}
}

func templateConversationStarters(starters []squadpack.ConversationStarter) []AgentConversationStarter {
	out := make([]AgentConversationStarter, 0, len(starters))
	for _, s := range starters {
		out = append(out, AgentConversationStarter{Label: s.Label, Prompt: s.Prompt})
	}
	return out
}

// templateAvatar keeps the emoji avatar of a package and suggests a robot
// avatar for a member without one.
func templateAvatar(avatar string, existing []pgtype.Text) pgtype.Text {
	if avatar != "" {
		return pgtype.Text{String: avatar, Valid: true}
	}
	return pgtype.Text{String: suggestRobot(existing), Valid: true}
}

// rewriteTemplateAgentTokens replaces the portable tokens in the instructions
// and the starters of a created agent with the links to the rows the
// application created.
func rewriteTemplateAgentTokens(ctx context.Context, qtx *db.Queries, apply *templateApply, i int) error {
	applied := &apply.agents[i]
	rewrite := func(text string) string {
		return squadpack.RewriteTokens(text, apply.roster, apply.skillTokens)
	}
	starters := applied.starters
	for j := range starters {
		starters[j].Label = rewrite(starters[j].Label)
		starters[j].Prompt = rewrite(starters[j].Prompt)
	}
	startersJSON, err := json.Marshal(starters)
	if err != nil {
		return err
	}
	agent, err := qtx.UpdateAgent(ctx, db.UpdateAgentParams{
		ID:                   applied.agent.ID,
		Instructions:         pgtype.Text{String: rewrite(applied.member.Instructions), Valid: true},
		ConversationStarters: startersJSON,
	})
	if err != nil {
		return err
	}
	applied.agent = agent
	return nil
}

// createTemplateSquad creates the squad of the application with every created
// agent as a member. The agent the package marks as leader leads it; without
// a marked leader the first agent member does.
func (h *Handler) createTemplateSquad(ctx context.Context, qtx *db.Queries, r *http.Request, apply *templateApply, bp squadpack.Blueprint, name string) error {
	leader := 0
	for i, applied := range apply.agents {
		if applied.member.Leader {
			leader = i
			break
		}
	}
	if !apply.agents[leader].member.Leader {
		first := apply.agents[leader]
		apply.notices = append(apply.notices, TemplateNotice{
			Code:    "leader_defaulted",
			Message: fmt.Sprintf("No agent member is marked as the leader, so the first agent member %s leads the new squad.", memberLabel(first.member.Handle, first.member.Name)),
			Params:  map[string]any{"handle": first.member.Handle, "name": first.member.Name},
		})
	}
	avatar := pgtype.Text{}
	if bp.Avatar != "" {
		avatar = pgtype.Text{String: bp.Avatar, Valid: true}
	}
	squad, err := qtx.CreateSquad(ctx, db.CreateSquadParams{
		WorkspaceID: apply.wsUUID,
		Name:        name,
		Description: bp.Description,
		LeaderID:    apply.agents[leader].agent.ID,
		CreatorID:   apply.member.UserID,
		AvatarUrl:   avatar,
	})
	if err != nil {
		return err
	}
	squad, err = qtx.UpdateSquad(ctx, db.UpdateSquadParams{
		ID:           squad.ID,
		Instructions: pgtype.Text{String: squadpack.RewriteTokens(bp.Instructions, apply.roster, apply.skillTokens), Valid: true},
		HandoffMode:  pgtype.Text{String: bp.HandoffMode, Valid: true},
	})
	if err != nil {
		return err
	}
	workspaceID := uuidToString(apply.wsUUID)
	for i, applied := range apply.agents {
		if !h.memberCanWireAgent(r, apply.member, applied.agent, workspaceID) {
			return templateFail(http.StatusForbidden, "", nil, "The template agent %q cannot be added to the new squad because you do not have access to it.", applied.agent.Name)
		}
		role := strings.TrimSpace(applied.member.Role)
		if role == "" {
			role = "member"
			if i == leader {
				role = "leader"
			}
		}
		if _, err := qtx.AddSquadMember(ctx, db.AddSquadMemberParams{
			SquadID:    squad.ID,
			MemberType: "agent",
			MemberID:   applied.agent.ID,
			Role:       role,
		}); err != nil {
			return err
		}
	}
	apply.squad = &squad
	return nil
}

// recordTemplateApplied counts the application on the template and writes its
// activity entry.
func (h *Handler) recordTemplateApplied(ctx context.Context, qtx *db.Queries, r *http.Request, apply *templateApply) error {
	counted, err := qtx.IncrementWorkspaceTemplateApplied(ctx, db.IncrementWorkspaceTemplateAppliedParams{ID: apply.templateID, WorkspaceID: apply.wsUUID})
	if err != nil {
		return err
	}
	if counted == 0 {
		return templateFail(http.StatusNotFound, "", nil, "The template was not found.")
	}
	agentIDs := make([]string, 0, len(apply.agents))
	for _, applied := range apply.agents {
		agentIDs = append(agentIDs, uuidToString(applied.agent.ID))
	}
	var squadID any
	if apply.squad != nil {
		squadID = uuidToString(apply.squad.ID)
	}
	details, err := json.Marshal(map[string]any{
		"template_id": uuidToString(apply.templateID),
		"kind":        apply.kind,
		"squad_id":    squadID,
		"agent_ids":   agentIDs,
	})
	if err != nil {
		return err
	}
	workspaceID := uuidToString(apply.wsUUID)
	actorType, actorID := h.resolveActor(r, uuidToString(apply.member.UserID), workspaceID)
	_, err = qtx.CreateActivity(ctx, db.CreateActivityParams{
		ID:          dbid.NewV7(),
		WorkspaceID: apply.wsUUID,
		ActorType:   pgtype.Text{String: actorType, Valid: true},
		ActorID:     parseUUID(actorID),
		Action:      "template_applied",
		Details:     details,
	})
	return err
}

// announceAppliedTemplate publishes the events of the rows an application
// created. A failure here is logged: the rows are committed.
func (h *Handler) announceAppliedTemplate(r *http.Request, apply *templateApply) {
	ctx := r.Context()
	workspaceID := uuidToString(apply.wsUUID)
	actorType, actorID := h.resolveActor(r, uuidToString(apply.member.UserID), workspaceID)
	for _, skill := range apply.createdSkills {
		h.publishSkillChanged(protocol.EventSkillCreated, workspaceID, actorType, actorID, skill)
	}
	for _, applied := range apply.agents {
		if apply.runtimes[applied.runtimeID].Status == "online" {
			h.TaskService.ReconcileAgentStatus(ctx, applied.agent.ID)
			if agent, err := h.Queries.GetAgent(ctx, applied.agent.ID); err == nil {
				applied.agent = agent
			}
		}
		resp := h.agentToResponse(applied.agent)
		if err := h.attachAgentSkills(r, &resp, applied.agent.ID); err != nil {
			slog.Warn("apply template: load skills for event failed", "error", err, "agent_id", uuidToString(applied.agent.ID))
		}
		if err := h.enrichAgentResponseWithTargets(ctx, &resp, applied.agent.ID); err != nil {
			slog.Warn("apply template: load invocation targets for event failed", "error", err, "agent_id", uuidToString(applied.agent.ID))
		}
		h.publish(protocol.EventAgentCreated, workspaceID, actorType, actorID, map[string]any{"agent": broadcastAgentResponse(resp)})
	}
	if apply.squad == nil {
		return
	}
	resp, err := h.squadToResponseWithPreview(ctx, *apply.squad)
	if err != nil {
		slog.Warn("apply template: load squad for event failed", "error", err, "squad_id", uuidToString(apply.squad.ID))
		return
	}
	h.publish(protocol.EventSquadCreated, workspaceID, actorType, actorID, map[string]any{"squad": resp})
}

// deleteCreatedSkills removes the skills an application stored before its
// transaction, after that transaction was rolled back. Nothing refers to the
// skills at that point, so a failed removal is logged and left behind.
func (h *Handler) deleteCreatedSkills(ctx context.Context, wsUUID pgtype.UUID, skills []SkillResponse) {
	ctx = context.WithoutCancel(ctx)
	for _, skill := range skills {
		tx, err := h.TxStarter.Begin(ctx)
		if err != nil {
			slog.Warn("apply template: cannot start the skill cleanup", "error", err)
			continue
		}
		if err := deleteSkillRows(ctx, h.Queries.WithTx(tx), parseUUID(skill.ID), wsUUID); err != nil {
			_ = tx.Rollback(ctx)
			slog.Warn("apply template: skill cleanup failed", "error", err, "skill_id", skill.ID)
			continue
		}
		if err := tx.Commit(ctx); err != nil {
			slog.Warn("apply template: skill cleanup commit failed", "error", err, "skill_id", skill.ID)
		}
	}
}
