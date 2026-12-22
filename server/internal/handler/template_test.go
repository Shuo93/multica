package handler

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentconfig"
	"github.com/multica-ai/multica/server/internal/squadpack"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func templateSuffix() string {
	return strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
}

// templateCall runs a template handler as userID ("" is the workspace owner)
// and returns the response.
func templateCall(t *testing.T, handler func(http.ResponseWriter, *http.Request), userID, method, path string, body any, params map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	handler(w, squadScopeReq(userID, method, path, body, params))
	return w
}

func decodeTemplateResponse(t *testing.T, w *httptest.ResponseRecorder, target any) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), target); err != nil {
		t.Fatalf("decode response %q: %v", w.Body.String(), err)
	}
}

// templateErrorBody is the error response of a template request.
type templateErrorBody struct {
	Error  string         `json:"error"`
	Code   string         `json:"code"`
	Params map[string]any `json:"params"`
}

func decodeTemplateError(t *testing.T, w *httptest.ResponseRecorder) templateErrorBody {
	t.Helper()
	var body templateErrorBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error response %q: %v", w.Body.String(), err)
	}
	return body
}

// wantTemplateError fails the test unless w carries status with an error
// sentence and, for a coded error, code and params; an error without a code
// carries neither. It returns the decoded body.
func wantTemplateError(t *testing.T, w *httptest.ResponseRecorder, status int, code string, params map[string]any) templateErrorBody {
	t.Helper()
	body := decodeTemplateError(t, w)
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(w.Body.Bytes(), &keys)
	_, hasCode := keys["code"]
	_, hasParams := keys["params"]
	if w.Code != status || body.Code != code || hasCode != (code != "") || hasParams != (code != "") || body.Error == "" {
		t.Fatalf("error response = %d %q, want %d with code %q: %s", w.Code, body.Code, status, code, w.Body.String())
	}
	got, _ := json.Marshal(body.Params)
	want, _ := json.Marshal(params)
	if string(got) != string(want) {
		t.Fatalf("error params = %s, want %s", got, want)
	}
	return body
}

// wantNoticeParams fails the test unless the notices with code carry params, in
// this order, and returns them.
func wantNoticeParams(t *testing.T, notices []TemplateNotice, code string, params ...map[string]any) []TemplateNotice {
	t.Helper()
	found := noticesWithCode(notices, code)
	if len(found) != len(params) {
		t.Fatalf("notices %q carry %d entries with code %s, want %d", noticeCodes(notices), len(found), code, len(params))
	}
	for i, notice := range found {
		got, _ := json.Marshal(notice.Params)
		want, _ := json.Marshal(params[i])
		if string(got) != string(want) {
			t.Fatalf("params of the %s notice = %s, want %s", code, got, want)
		}
	}
	return found
}

func noticesWithCode(notices []TemplateNotice, code string) []TemplateNotice {
	var found []TemplateNotice
	for _, n := range notices {
		if n.Code == code {
			found = append(found, n)
		}
	}
	return found
}

// wantNoticeCodes fails the test unless the notices carry exactly codes, each
// once, and every message is a sentence.
func wantNoticeCodes(t *testing.T, notices []TemplateNotice, codes ...string) {
	t.Helper()
	if noticeCodes(notices) != strings.Join(codes, ",") {
		t.Fatalf("notices = %q, want %q", noticeCodes(notices), strings.Join(codes, ","))
	}
	for _, n := range notices {
		if n.Params == nil || !strings.HasSuffix(n.Message, ".") {
			t.Fatalf("notice %s has message %q and params %v", n.Code, n.Message, n.Params)
		}
	}
}

// templatePackageName parses the package a template exports and returns the
// name its SQUAD.md carries.
func templatePackageName(t *testing.T, templateID string) string {
	t.Helper()
	w := templateCall(t, testHandler.ExportTemplate, "", http.MethodGet, "/api/templates/x/export", nil, map[string]string{"id": templateID})
	parsed, err := squadpack.ParseZip(w.Body.Bytes())
	if err != nil {
		t.Fatalf("parse the export of %s: %v", templateID, err)
	}
	return parsed.Blueprint.Name
}

// templateImportRequest builds the multipart upload of a package; userID ""
// is the workspace owner, and an upload without a package has no file part.
func templateImportRequest(userID string, pkg []byte, fields map[string]string) *http.Request {
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	for name, value := range fields {
		_ = form.WriteField(name, value)
	}
	if pkg != nil {
		part, _ := form.CreateFormFile("file", "template.squad")
		_, _ = part.Write(pkg)
	}
	_ = form.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/templates/import", &buf)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-User-ID", testUserID)
	if userID != "" {
		req.Header.Set("X-User-ID", userID)
	}
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	return withURLParam(req, "workspaceId", testWorkspaceID)
}

func templateZip(t *testing.T, bp squadpack.Blueprint) []byte {
	t.Helper()
	pkg, err := squadpack.PackZip(bp)
	if err != nil {
		t.Fatalf("pack blueprint: %v", err)
	}
	return pkg
}

func templateRawZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		entry, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

// templateEditorLabel escapes the characters that would end a link label, the
// way the editor writes the name of an agent or a skill into a link.
func templateEditorLabel(name string) string {
	return strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `(`, `\(`, `)`, `\)`).Replace(name)
}

func trackTemplate(t *testing.T, templateID string) {
	t.Helper()
	dbfx.Cleanup(t, `DELETE FROM workspace_template WHERE id = $1`, templateID)
}

func deleteTemplateTestSkill(skillID pgtype.UUID) {
	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		return
	}
	if err := deleteSkillRows(ctx, db.New(tx), skillID, parseUUID(testWorkspaceID)); err != nil {
		_ = tx.Rollback(ctx)
		return
	}
	_ = tx.Commit(ctx)
}

// templateSkill creates a skill the test user owns, with the given visibility.
func templateSkill(t *testing.T, name, content, visibility string) db.Skill {
	t.Helper()
	skill, err := testHandler.Queries.CreateSkill(t.Context(), db.CreateSkillParams{
		WorkspaceID: parseUUID(testWorkspaceID),
		Name:        name,
		Description: "Description of " + name,
		Content:     content,
		Config:      []byte(`{}`),
		CreatedBy:   parseUUID(testUserID),
		Visibility:  visibility,
		VisibleTo:   []pgtype.UUID{},
	})
	if err != nil {
		t.Fatalf("create skill %s: %v", name, err)
	}
	t.Cleanup(func() {
		deleteTemplateTestSkill(skill.ID)
	})
	return skill
}

func templateBindSkill(t *testing.T, agentID string, skill db.Skill) {
	t.Helper()
	if err := testHandler.Queries.AddAgentSkill(t.Context(), db.AddAgentSkillParams{AgentID: parseUUID(agentID), SkillID: skill.ID}); err != nil {
		t.Fatalf("bind skill %s: %v", skill.Name, err)
	}
}

func templateAddSquadMember(t *testing.T, squadID string, body map[string]any) {
	t.Helper()
	w := templateCall(t, testHandler.AddSquadMember, "", http.MethodPost, "/api/squads/members", body, map[string]string{"id": squadID})
	if w.Code != http.StatusCreated {
		t.Fatalf("add squad member %+v: %d %s", body, w.Code, w.Body.String())
	}
}

// templateCrew is the squad a save or an apply test works from: a leader and a
// worker agent, a skill bound to the worker, a human member, and instructions
// that link them.
type templateCrew struct {
	leadID, workerID, squadID string
	skill                     db.Skill
}

func newTemplateCrew(t *testing.T, suffix string) templateCrew {
	t.Helper()
	leadName, workerName := "tpl-lead-"+suffix, "tpl-worker-"+suffix
	crew := templateCrew{}
	crew.leadID = createHandlerTestAgent(t, leadName, nil)
	crew.workerID = createHandlerTestAgent(t, workerName, nil)
	crew.skill = templateSkill(t, "tpl-playbook-"+suffix, "Ship with care.\n", "workspace")
	templateBindSkill(t, crew.workerID, crew.skill)

	leadLink := "[@" + leadName + "](mention://agent/" + crew.leadID + ")"
	workerLink := "[@" + workerName + "](mention://agent/" + crew.workerID + ")"
	skillLink := "[" + crew.skill.Name + "](slash://skill/" + uuidToString(crew.skill.ID) + ")"
	dbfx.Exec(t, `UPDATE agent SET instructions = $2, avatar_url = $3 WHERE id = $1`, crew.leadID,
		"Delegate to "+workerLink+" and follow [the playbook](slash://skill/"+uuidToString(crew.skill.ID)+").", "emoji:👑")
	dbfx.Exec(t, `UPDATE agent SET instructions = $2, conversation_starters = $3::jsonb, custom_env = $4::jsonb WHERE id = $1`, crew.workerID,
		"Follow "+skillLink+" and report to "+leadLink+".",
		`[{"label":"Plan","prompt":"Plan the week with `+leadLink+` using [the playbook](slash://skill/`+uuidToString(crew.skill.ID)+`)."}]`,
		`{"API_TOKEN":"tpl-secret-`+suffix+`"}`)

	squad := createSquadAs(t, "", "tpl-crew-"+suffix, crew.leadID)
	crew.squadID = squad.ID
	templateAddSquadMember(t, squad.ID, map[string]any{"member_type": "agent", "member_id": crew.workerID, "role": "Principal Engineer"})
	templateAddSquadMember(t, squad.ID, map[string]any{"member_type": "member", "member_id": testUserID, "role": "Decision Maker"})
	w := templateCall(t, testHandler.UpdateSquad, "", http.MethodPut, "/api/squads", map[string]any{
		"handoff_mode": "leader",
		"instructions": "Work flows from " + workerLink + " to " + leadLink + ".",
	}, map[string]string{"id": squad.ID})
	if w.Code != http.StatusOK {
		t.Fatalf("update squad: %d %s", w.Code, w.Body.String())
	}
	return crew
}

// saveTemplateAs saves an agent or a squad as a template and returns the
// response.
func saveTemplateAs(t *testing.T, userID, kind, sourceID, name string) TemplateMutationResponse {
	t.Helper()
	body := map[string]any{"kind": kind, "source_id": sourceID}
	if name != "" {
		body["name"] = name
	}
	w := templateCall(t, testHandler.CreateTemplate, userID, http.MethodPost, "/api/templates", body, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("save %s template: %d %s", kind, w.Code, w.Body.String())
	}
	var resp TemplateMutationResponse
	decodeTemplateResponse(t, w, &resp)
	trackTemplate(t, resp.Template.ID)
	return resp
}

// importTemplateAs uploads a package. A template it creates is removed when
// the test ends.
func importTemplateAs(t *testing.T, userID string, pkg []byte, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.ImportTemplate(w, templateImportRequest(userID, pkg, fields))
	if w.Code == http.StatusCreated {
		var resp TemplateMutationResponse
		decodeTemplateResponse(t, w, &resp)
		trackTemplate(t, resp.Template.ID)
	}
	return w
}

// applyTemplateAs applies a template and returns its response with the
// decoded body, which is nil when the request failed. What a successful
// application created is removed when the test ends.
func applyTemplateAs(t *testing.T, userID, templateID string, body map[string]any) (*httptest.ResponseRecorder, *ApplyTemplateResponse) {
	t.Helper()
	w := templateCall(t, testHandler.ApplyTemplate, userID, http.MethodPost, "/api/templates/apply", body, map[string]string{"id": templateID})
	if w.Code != http.StatusCreated {
		return w, nil
	}
	var resp ApplyTemplateResponse
	decodeTemplateResponse(t, w, &resp)
	cleanupAppliedTemplate(t, templateID, &resp)
	return w, &resp
}

func cleanupAppliedTemplate(t *testing.T, templateID string, resp *ApplyTemplateResponse) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		for _, skill := range resp.Skills {
			if skill.Status == templateSkillReused {
				continue
			}
			var skillID string
			err := testPool.QueryRow(ctx, `SELECT id FROM skill WHERE workspace_id = $1 AND name = $2`, testWorkspaceID, skill.Name).Scan(&skillID)
			if err == nil {
				deleteTemplateTestSkill(parseUUID(skillID))
			}
		}
		if resp.Squad != nil {
			_, _ = testPool.Exec(ctx, `DELETE FROM squad_member WHERE squad_id = $1`, resp.Squad.ID)
			_, _ = testPool.Exec(ctx, `DELETE FROM squad WHERE id = $1`, resp.Squad.ID)
		}
		for _, agent := range resp.Agents {
			_, _ = testPool.Exec(ctx, `DELETE FROM agent WHERE id = $1`, agent.ID)
		}
		_, _ = testPool.Exec(ctx, `DELETE FROM activity_log WHERE workspace_id = $1 AND action = 'template_applied' AND details->>'template_id' = $2`,
			testWorkspaceID, templateID)
	})
}

// countSuffix counts the rows of table in the test workspace whose name
// contains suffix.
func countSuffix(t *testing.T, table, suffix string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM `+table+` WHERE workspace_id = $1 AND name LIKE '%' || $2 || '%'`, testWorkspaceID, suffix)
}

func noticeCodes(notices []TemplateNotice) string {
	codes := make([]string, 0, len(notices))
	for _, n := range notices {
		codes = append(codes, n.Code)
	}
	return strings.Join(codes, ",")
}

func templateStarterPrompts(t *testing.T, agentID string) []string {
	t.Helper()
	var starters []AgentConversationStarter
	dbfx.QueryRow(t, `SELECT conversation_starters FROM agent WHERE id = $1`, agentID).Scan(&starters)
	prompts := make([]string, 0, len(starters))
	for _, s := range starters {
		prompts = append(prompts, s.Prompt)
	}
	return prompts
}

func templateBoundSkillIDs(t *testing.T, agentID string) []string {
	t.Helper()
	ids, err := testHandler.Queries.ListAgentSkillIDs(t.Context(), parseUUID(agentID))
	if err != nil {
		t.Fatalf("list skills of agent %s: %v", agentID, err)
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, uuidToString(id))
	}
	return out
}

func templateListIDs(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	var listed []TemplateSummaryResponse
	decodeTemplateResponse(t, w, &listed)
	ids := make([]string, 0, len(listed))
	for _, summary := range listed {
		ids = append(ids, summary.ID)
	}
	return ids
}

func TestCreateTemplate_FromSquad(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	crew := newTemplateCrew(t, suffix)
	leadName, workerName, skillName := "tpl-lead-"+suffix, "tpl-worker-"+suffix, crew.skill.Name

	w := templateCall(t, testHandler.CreateTemplate, "", http.MethodPost, "/api/templates", map[string]any{
		"kind": "squad", "source_id": crew.squadID, "name": "Delivery " + suffix, "description": "Fixed crew.",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateTemplate: %d %s", w.Code, w.Body.String())
	}
	var resp TemplateMutationResponse
	decodeTemplateResponse(t, w, &resp)
	tpl := resp.Template
	trackTemplate(t, tpl.ID)

	if tpl.Kind != "squad" || tpl.SourceType != "squad" || tpl.SourceID == nil || *tpl.SourceID != crew.squadID ||
		tpl.SourceName == nil || *tpl.SourceName != "tpl-crew-"+suffix {
		t.Fatalf("source of the squad template: %+v", tpl.TemplateSummaryResponse)
	}
	if tpl.Name != "Delivery "+suffix || tpl.Description != "Fixed crew." || tpl.MemberCount != 2 || tpl.SkillCount != 1 ||
		tpl.AppliedCount != 0 || tpl.LastAppliedAt != nil || tpl.CreatedBy.ID != testUserID {
		t.Fatalf("summary of the squad template: %+v", tpl.TemplateSummaryResponse)
	}
	if tpl.Preview.HandoffMode != "leader" || tpl.Preview.Instructions != "Work flows from @"+workerName+" to @"+leadName+"." {
		t.Fatalf("preview of the squad: %+v", tpl.Preview)
	}
	members := tpl.Preview.Members
	if len(members) != 3 || members[0].Handle != leadName || members[0].Name != leadName || !members[0].IsLeader || members[0].IsHuman ||
		members[0].Instructions != "Delegate to @"+workerName+" and follow $"+skillName+"." {
		t.Fatalf("the leader in the preview: %+v", members)
	}
	if members[1].Handle != workerName || members[1].Name != workerName || members[1].IsLeader || members[1].IsHuman || members[1].Role != "Principal Engineer" ||
		strings.Join(members[1].SkillRefs, ",") != "./skills/"+skillName ||
		members[1].Instructions != "Follow $"+skillName+" and report to @"+leadName+"." ||
		strings.Join(members[1].SecretFields, ",") != "custom_env" {
		t.Fatalf("the worker in the preview: %+v", members[1])
	}
	if !members[2].IsHuman || members[2].Handle != "decision-maker" || members[2].Name != "" || members[2].Role != "Decision Maker" {
		t.Fatalf("the human member in the preview: %+v", members[2])
	}
	if len(tpl.Preview.Skills) != 1 ||
		tpl.Preview.Skills[0] != (TemplatePreviewSkillResponse{Name: skillName, Description: "Description of " + skillName, Source: "bundled"}) {
		t.Fatalf("preview skills: %+v", tpl.Preview.Skills)
	}
	wantNoticeCodes(t, resp.Notices, "secrets_excluded")
	notices := wantNoticeParams(t, resp.Notices, "secrets_excluded", map[string]any{"handle": workerName, "name": workerName, "fields": []string{"custom_env"}})
	if notices[0].Message != fmt.Sprintf("The source agent %q (%q) had custom_env configured; these settings are not part of the template and must be provided again after it is applied.", workerName, workerName) {
		t.Fatalf("message of the secrets_excluded notice: %q", notices[0].Message)
	}

	ew := templateCall(t, testHandler.ExportTemplate, "", http.MethodGet, "/api/templates/x/export", nil, map[string]string{"id": tpl.ID})
	if ew.Code != http.StatusOK || ew.Header().Get("Content-Type") != "application/zip" ||
		ew.Header().Get("Content-Disposition") != `attachment; filename="Delivery `+suffix+`.squad"` {
		t.Fatalf("ExportTemplate: %d headers %v", ew.Code, ew.Header())
	}
	if int32(ew.Body.Len()) != tpl.SizeBytes {
		t.Fatalf("size_bytes = %d, the package has %d bytes", tpl.SizeBytes, ew.Body.Len())
	}
	root := "tpl-crew-" + suffix
	files := readZipMap(t, ew.Body.Bytes())
	for _, name := range []string{"SQUAD.md", "agents/" + leadName + ".md", "agents/" + workerName + ".md", "skills/" + skillName + "/SKILL.md", "multica-template.json"} {
		if _, ok := files[root+"/"+name]; !ok {
			t.Fatalf("the package has no %s; files: %v", name, files)
		}
	}
	if squadDoc := files[root+"/SQUAD.md"]; !strings.Contains(squadDoc, "name: Delivery "+suffix+"\n") {
		t.Fatalf("the package does not carry the template name: %s", squadDoc)
	}
	if agentDoc := files[root+"/agents/"+workerName+".md"]; !strings.Contains(agentDoc, "@"+leadName) ||
		!strings.Contains(agentDoc, "$"+skillName) || !strings.Contains(agentDoc, "./skills/"+skillName) {
		t.Fatalf("agent file: %s", agentDoc)
	}
	if leadDoc := files[root+"/agents/"+leadName+".md"]; !strings.Contains(leadDoc, "follow $"+skillName+".") || strings.Contains(leadDoc, "the playbook") {
		t.Fatalf("the skill link of the leader does not carry the skill name: %s", leadDoc)
	}
	parsed, err := squadpack.ParseZip(ew.Body.Bytes())
	if err != nil {
		t.Fatalf("parse the export: %v", err)
	}
	if parsed.Blueprint.Name != "Delivery "+suffix || parsed.Blueprint.Members[0].Instructions != "Delegate to @"+workerName+" and follow $"+skillName+"." {
		t.Fatalf("name and leader instructions of the export: %q, %q", parsed.Blueprint.Name, parsed.Blueprint.Members[0].Instructions)
	}
	if len(parsed.Secrets) != 1 || parsed.Secrets[0].Handle != workerName || strings.Join(parsed.Secrets[0].SecretFields, ",") != "custom_env" {
		t.Fatalf("secret presence of the export: %+v", parsed.Secrets)
	}
	for name, content := range files {
		for _, leak := range []string{"tpl-secret-" + suffix, "mention://", "slash://", crew.leadID, crew.workerID, crew.squadID, testUserID} {
			if strings.Contains(content, leak) {
				t.Errorf("%s leaks %q", name, leak)
			}
		}
	}

	unnamed := saveTemplateAs(t, "", "squad", crew.squadID, "")
	if templatePackageName(t, unnamed.Template.ID) != "tpl-crew-"+suffix || unnamed.Template.Name != "tpl-crew-"+suffix {
		t.Fatalf("a template saved without a name is %q and its package %q", unnamed.Template.Name, templatePackageName(t, unnamed.Template.ID))
	}
}

func TestCreateTemplate_FromAgent(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	agentName, skillName, importedName := "tpl-solo-"+suffix, "tpl-solo-skill-"+suffix, "tpl-solo-imported-"+suffix
	agentID := createHandlerTestAgent(t, agentName, nil)
	skill := templateSkill(t, skillName, "Work alone.\n", "members")
	templateBindSkill(t, agentID, skill)
	imported := templateSkill(t, importedName, "Imported earlier.\n", "members")
	templateBindSkill(t, agentID, imported)
	sourceURL := "https://github.com/example/skills/tree/main/skills/solo-importer"
	dbfx.Exec(t, `UPDATE skill SET config = jsonb_build_object('origin', jsonb_build_object('type', 'github', 'source_url', $2::text)) WHERE id = $1`,
		uuidToString(imported.ID), sourceURL)
	dbfx.Exec(t, `UPDATE agent SET description = $2, instructions = $3, avatar_url = $4, runtime_config = $5::jsonb WHERE id = $1`, agentID,
		"Works alone.", "Use [solo skill](slash://skill/"+uuidToString(skill.ID)+") and [the importer](slash://skill/"+uuidToString(imported.ID)+").",
		"emoji:🧪", `{"session":{"mode":"local"}}`)

	saved := saveTemplateAs(t, "", "agent", agentID, "")
	tpl := saved.Template
	if tpl.Kind != "agent" || tpl.SourceType != "agent" || tpl.Name != agentName || tpl.Description != "" ||
		tpl.MemberCount != 1 || tpl.SkillCount != 2 || tpl.SourceID == nil || *tpl.SourceID != agentID ||
		tpl.SourceName == nil || *tpl.SourceName != agentName {
		t.Fatalf("summary of the agent template: %+v", tpl.TemplateSummaryResponse)
	}
	if tpl.Preview.HandoffMode != "direct" || tpl.Preview.Instructions != "" || len(tpl.Preview.Members) != 1 ||
		len(tpl.Preview.Skills) != 2 ||
		tpl.Preview.Skills[0] != (TemplatePreviewSkillResponse{Name: skillName, Description: "Description of " + skillName, Source: "bundled"}) ||
		tpl.Preview.Skills[1] != (TemplatePreviewSkillResponse{Name: "solo-importer", Source: "url"}) {
		t.Fatalf("preview of the agent template: %+v", tpl.Preview)
	}
	member := tpl.Preview.Members[0]
	if member.Handle != agentName || member.Name != agentName || !member.IsLeader || member.IsHuman ||
		member.Instructions != "Use $"+skillName+" and $"+importedName+"." ||
		strings.Join(member.SkillRefs, ",") != sourceURL+",./skills/"+skillName {
		t.Fatalf("preview member: %+v", member)
	}
	if strings.Join(member.SecretFields, ",") != "runtime_config" {
		t.Fatalf("secret fields of the preview member: %+v", member)
	}
	wantNoticeCodes(t, saved.Notices, "secrets_excluded")
	wantNoticeParams(t, saved.Notices, "secrets_excluded", map[string]any{"handle": agentName, "name": agentName, "fields": []string{"runtime_config"}})

	ew := templateCall(t, testHandler.ExportTemplate, "", http.MethodGet, "/api/templates/x/export", nil, map[string]string{"id": tpl.ID})
	files := readZipMap(t, ew.Body.Bytes())
	squadDoc := files[agentName+"/SQUAD.md"]
	if !strings.Contains(squadDoc, "name: "+agentName+"\n") || !strings.Contains(squadDoc, "mode: direct") ||
		!strings.Contains(squadDoc, "agent: ./agents/"+agentName+".md") || strings.Contains(squadDoc, "Instructions") {
		t.Fatalf("SQUAD.md of an agent template: %s", squadDoc)
	}
	agentDoc := files[agentName+"/agents/"+agentName+".md"]
	if !strings.Contains(agentDoc, "Works alone.") || !strings.Contains(agentDoc, "Use $"+skillName+" and $"+importedName+".") ||
		!strings.Contains(agentDoc, "./skills/"+skillName) || !strings.Contains(agentDoc, sourceURL) ||
		strings.Contains(agentDoc, `"session"`) || strings.Contains(agentDoc, "slash://") {
		t.Fatalf("agent file: %s", agentDoc)
	}
	if _, bundled := files[agentName+"/skills/"+importedName+"/SKILL.md"]; bundled {
		t.Fatalf("a skill imported from GitHub is bundled into the package instead of referenced by its URL: %v", files)
	}
	parsed, err := squadpack.ParseZip(ew.Body.Bytes())
	if err != nil {
		t.Fatalf("parse the export: %v", err)
	}
	if parsed.Blueprint.Avatar != "emoji:🧪" || len(parsed.Blueprint.Members) != 1 || parsed.Blueprint.Members[0].Avatar != "emoji:🧪" ||
		parsed.Blueprint.Members[0].Description != "Works alone." {
		t.Fatalf("parsed export of the agent template: %+v", parsed)
	}
	if len(parsed.Blueprint.Skills) != 1 || parsed.Blueprint.Skills[0].Name != skillName ||
		len(parsed.URLSkills) != 1 || parsed.URLSkills[0] != sourceURL {
		t.Fatalf("bundled and referenced skills of the agent template: %+v", parsed)
	}
	if len(parsed.Secrets) != 1 || parsed.Secrets[0].Handle != agentName ||
		strings.Join(parsed.Secrets[0].SecretFields, ",") != "runtime_config" {
		t.Fatalf("secret presence of the agent template: %+v", parsed.Secrets)
	}
}

func TestCreateTemplate_ReportsWhatIsLeftOut(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	memberID := createPlainMember(t, "tpl-viewer-"+suffix+"@multica.test")
	leadID := createHandlerTestAgent(t, "tpl-pub-lead-"+suffix, nil)
	workerID := createHandlerTestAgent(t, "tpl-pub-worker-"+suffix, nil)
	restricted := templateSkill(t, "tpl-hidden-"+suffix, "Owner only.\n", "members")
	templateBindSkill(t, workerID, restricted)
	templateBindSkill(t, workerID, templateSkill(t, "tpl-secret-notes-"+suffix, "Owner only.\n", "members"))
	privateID := dbfx.Agent(t, "tpl-private-"+suffix, "", testutil.Cols{
		"visibility": "private", "permission_mode": "private", "instructions": "PRIVATE_INSTRUCTIONS",
	})
	privateToo := dbfx.Agent(t, "tpl-hidden-agent-"+suffix, "", testutil.Cols{
		"visibility": "private", "permission_mode": "private", "instructions": "PRIVATE_INSTRUCTIONS",
	})
	squad := createSquadAs(t, "", "tpl-mixed-"+suffix, leadID)
	templateAddSquadMember(t, squad.ID, map[string]any{"member_type": "agent", "member_id": workerID, "role": "Worker"})
	templateAddSquadMember(t, squad.ID, map[string]any{"member_type": "agent", "member_id": privateID, "role": "Auditor"})
	templateAddSquadMember(t, squad.ID, map[string]any{"member_type": "agent", "member_id": privateToo, "role": "Reviewer"})
	retiredA, retiredB, retiredLead := "tpl-retired-a-"+suffix, "tpl-retired-b-"+suffix, "tpl-pub-lead-"+suffix
	for _, name := range []string{retiredA, retiredB} {
		archivedID := createHandlerTestAgent(t, name, nil)
		dbfx.Exec(t, `UPDATE agent SET archived_at = now() WHERE id = $1`, archivedID)
		dbfx.InsertNoID(t, "squad_member", testutil.Cols{"squad_id": squad.ID, "member_type": "agent", "member_id": archivedID, "role": "Retired"},
			"squad_id = $1", squad.ID)
	}
	archivedLead := createHandlerTestAgent(t, "tpl-retired-lead-"+suffix, nil)
	dbfx.Exec(t, `UPDATE agent SET name = $2, archived_at = now() WHERE id = $1`, archivedLead, retiredLead)
	dbfx.InsertNoID(t, "squad_member", testutil.Cols{"squad_id": squad.ID, "member_type": "agent", "member_id": archivedLead, "role": "Retired lead"},
		"squad_id = $1", squad.ID)

	w := templateCall(t, testHandler.CreateTemplate, memberID, http.MethodPost, "/api/templates", map[string]any{
		"kind": "agent", "source_id": privateID,
	}, nil)
	wantTemplateError(t, w, http.StatusForbidden, "", nil)

	saved := saveTemplateAs(t, memberID, "squad", squad.ID, "")
	tpl := saved.Template
	if tpl.MemberCount != 2 || tpl.SkillCount != 0 {
		t.Fatalf("a plain member's template holds the two accessible agents and no skill: %+v", tpl.TemplateSummaryResponse)
	}
	if len(tpl.Preview.Members) != 2 {
		t.Fatalf("the template lists %d members, want the two accessible agents: %+v", len(tpl.Preview.Members), tpl.Preview.Members)
	}
	for _, m := range tpl.Preview.Members {
		if m.Handle == "tpl-private-"+suffix || strings.Contains(m.Instructions, "PRIVATE_INSTRUCTIONS") {
			t.Fatalf("the private agent reached the template: %+v", m)
		}
	}
	wantNoticeCodes(t, saved.Notices, "member_inaccessible", "member_archived", "skill_restricted")
	if message := wantNoticeParams(t, saved.Notices, "member_inaccessible", map[string]any{"count": 2})[0].Message; message != "2 squad members were left out of the template because you do not have access to them." {
		t.Fatalf("message of the member_inaccessible notice: %q", message)
	}
	archived := wantNoticeParams(t, saved.Notices, "member_archived", map[string]any{
		"handles": []string{retiredLead + "-2", retiredA, retiredB}, "names": []string{retiredLead, retiredA, retiredB},
	})[0]
	if archived.Message != fmt.Sprintf("The archived squad members were left out of the template because they are not the leader: %q, %q and %q.", retiredLead, retiredA, retiredB) {
		t.Fatalf("message of the member_archived notice: %q", archived.Message)
	}
	for _, n := range saved.Notices {
		for _, name := range []string{"PRIVATE_INSTRUCTIONS", "tpl-private-", "tpl-hidden-agent-", restricted.Name} {
			if strings.Contains(n.Message, name) {
				t.Fatalf("notice %s names %q: %q", n.Code, name, n.Message)
			}
		}
	}

	solo := saveTemplateAs(t, memberID, "agent", workerID, "")
	if solo.Template.MemberCount != 1 || solo.Template.SkillCount != 0 || len(solo.Template.Preview.Skills) != 0 {
		t.Fatalf("an agent template keeps a skill the caller may not view out: %+v", solo.Template.TemplateSummaryResponse)
	}
	wantNoticeCodes(t, solo.Notices, "skill_restricted")
	if message := wantNoticeParams(t, solo.Notices, "skill_restricted", map[string]any{"count": 2})[0].Message; message != "2 skills were left out of the template because you do not have access to them." {
		t.Fatalf("message of the skill_restricted notice: %q", message)
	}
}

func TestCreateTemplate_RejectsInvalidRequests(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	cases := []struct {
		name   string
		body   map[string]any
		status int
	}{
		{"unknown kind", map[string]any{"kind": "project", "source_id": testUserID}, http.StatusBadRequest},
		{"invalid source id", map[string]any{"kind": "agent", "source_id": "not-a-uuid"}, http.StatusBadRequest},
		{"unknown agent", map[string]any{"kind": "agent", "source_id": uuid.NewString()}, http.StatusNotFound},
		{"unknown squad", map[string]any{"kind": "squad", "source_id": uuid.NewString()}, http.StatusNotFound},
		{"long description", map[string]any{
			"kind": "agent", "source_id": uuid.NewString(), "description": strings.Repeat("d", maxAgentDescriptionLength+1),
		}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := templateCall(t, testHandler.CreateTemplate, "", http.MethodPost, "/api/templates", tc.body, nil)
			wantTemplateError(t, w, tc.status, "", nil)
		})
	}
}

func TestImportTemplate_InfersKindFromThePackage(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	agentPackage := templateZip(t, squadpack.Blueprint{
		Slug: "solo", Name: "Solo " + suffix, HandoffMode: "direct",
		Members: []squadpack.Member{{Kind: "agent", Handle: "solo", Name: "Solo " + suffix, Leader: true, Instructions: "Work alone."}},
	})
	w := importTemplateAs(t, "", agentPackage, map[string]string{"name": "Imported solo " + suffix})
	if w.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", w.Code, w.Body.String())
	}
	var resp TemplateMutationResponse
	decodeTemplateResponse(t, w, &resp)
	tpl := resp.Template
	if tpl.Kind != "agent" || tpl.SourceType != "file" || tpl.SourceID != nil || tpl.SourceName != nil ||
		tpl.Name != "Imported solo "+suffix || tpl.MemberCount != 1 || tpl.SkillCount != 0 {
		t.Fatalf("imported agent template: %+v", tpl.TemplateSummaryResponse)
	}
	if len(tpl.Preview.Members) != 1 || tpl.Preview.Members[0].Instructions != "Work alone." || len(resp.Notices) != 0 {
		t.Fatalf("preview %+v, notices %+v", tpl.Preview, resp.Notices)
	}
	if name := templatePackageName(t, tpl.ID); name != "Imported solo "+suffix {
		t.Fatalf("a template imported with a name carries %q in its package", name)
	}

	squadPackage := templateZip(t, squadpack.Blueprint{
		Slug: "crew", Name: "Crew " + suffix, HandoffMode: "leader",
		Members: []squadpack.Member{
			{Kind: "agent", Handle: "lead", Name: "Lead " + suffix, Leader: true},
			{Kind: "human", Handle: "approver", Role: "Decision Maker"},
		},
		Skills: []squadpack.BundledSkill{{Slug: "guide", Name: "guide-" + suffix, Content: "# Guide\n"}},
	})
	w = importTemplateAs(t, "", squadPackage, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", w.Code, w.Body.String())
	}
	decodeTemplateResponse(t, w, &resp)
	tpl = resp.Template
	if tpl.Kind != "squad" || tpl.Name != "Crew "+suffix || tpl.MemberCount != 1 || tpl.SkillCount != 1 {
		t.Fatalf("imported squad template: %+v", tpl.TemplateSummaryResponse)
	}
	if name := templatePackageName(t, tpl.ID); name != "Crew "+suffix {
		t.Fatalf("a template imported without a name carries %q in its package", name)
	}
	if len(tpl.Preview.Members) != 2 || tpl.Preview.Members[0].Name != "Lead "+suffix || !tpl.Preview.Members[1].IsHuman || tpl.Preview.Members[1].Name != "" ||
		len(tpl.Preview.Skills) != 1 || tpl.Preview.Skills[0].Name != "guide-"+suffix {
		t.Fatalf("preview: %+v", tpl.Preview)
	}
}

func TestImportTemplate_RejectsInvalidUploads(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	w := httptest.NewRecorder()
	testHandler.ImportTemplate(w, templateImportRequest("", nil, nil))
	if body := wantTemplateError(t, w, http.StatusBadRequest, "", nil); !strings.Contains(body.Error, "file is required") {
		t.Fatalf("an import without a file: %d %s", w.Code, w.Body.String())
	}

	w = importTemplateAs(t, "", []byte("not a zip"), nil)
	wantTemplateError(t, w, http.StatusBadRequest, "template_invalid", map[string]any{})

	w = importTemplateAs(t, "", templateRawZip(t, map[string]string{"README.md": "No squad here.\n"}), nil)
	wantTemplateError(t, w, http.StatusBadRequest, "template_invalid", map[string]any{})

	oversized := append(templateZip(t, squadpack.Blueprint{Name: "Too big", Members: []squadpack.Member{{Kind: "agent", Handle: "a", Name: "A"}}}),
		bytes.Repeat([]byte{0}, maxTemplatePackageBytes)...)
	w = httptest.NewRecorder()
	testHandler.ImportTemplate(w, templateImportRequest("", oversized, nil))
	wantTemplateError(t, w, http.StatusRequestEntityTooLarge, "", nil)
}

func TestExportTemplate_RoundTripsThePackage(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	agentID := createHandlerTestAgent(t, "tpl-round-"+suffix, nil)
	skill := templateSkill(t, "tpl-round-skill-"+suffix, "Guide.\n", "workspace")
	templateBindSkill(t, agentID, skill)
	saved := templateCall(t, testHandler.CreateTemplate, "", http.MethodPost, "/api/templates", map[string]any{
		"kind": "agent", "source_id": agentID, "name": "交付 " + suffix,
	}, nil)
	if saved.Code != http.StatusCreated || !strings.Contains(saved.Body.String(), `"notices":[]`) {
		t.Fatalf("a save without anything to report: %d %s", saved.Code, saved.Body.String())
	}
	var created TemplateMutationResponse
	decodeTemplateResponse(t, saved, &created)
	tpl := created.Template
	trackTemplate(t, tpl.ID)

	ew := templateCall(t, testHandler.ExportTemplate, "", http.MethodGet, "/api/templates/x/export", nil, map[string]string{"id": tpl.ID})
	if ew.Code != http.StatusOK {
		t.Fatalf("ExportTemplate: %d %s", ew.Code, ew.Body.String())
	}
	disposition := ew.Header().Get("Content-Disposition")
	if !strings.HasPrefix(disposition, `attachment; filename="交付 `+suffix+`.squad"; filename*=utf-8''`) ||
		ew.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download headers: %q", disposition)
	}

	w := importTemplateAs(t, "", ew.Body.Bytes(), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("re-import: %d %s", w.Code, w.Body.String())
	}
	var resp TemplateMutationResponse
	decodeTemplateResponse(t, w, &resp)
	reimported := resp.Template
	if reimported.SourceType != "file" || reimported.Kind != tpl.Kind || reimported.Name != "交付 "+suffix ||
		reimported.MemberCount != 1 || reimported.SkillCount != 1 {
		t.Fatalf("re-imported template: %+v", reimported.TemplateSummaryResponse)
	}
	if name := templatePackageName(t, reimported.ID); name != "交付 "+suffix {
		t.Fatalf("the re-imported package carries the name %q", name)
	}
	again := templateCall(t, testHandler.ExportTemplate, "", http.MethodGet, "/api/templates/x/export", nil, map[string]string{"id": reimported.ID})
	if !bytes.Equal(again.Body.Bytes(), ew.Body.Bytes()) {
		t.Fatalf("export, import and export changed the package: %d bytes, then %d", ew.Body.Len(), again.Body.Len())
	}

	missing := templateCall(t, testHandler.ExportTemplate, "", http.MethodGet, "/api/templates/x/export", nil, map[string]string{"id": uuid.NewString()})
	if missing.Code != http.StatusNotFound {
		t.Fatalf("exporting an unknown template: %d %s", missing.Code, missing.Body.String())
	}
}

func TestApplyTemplate_CreatesSquadAgentsAndSkills(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	ctx := t.Context()
	crew := newTemplateCrew(t, suffix)
	leadName, workerName, skillName := "tpl-lead-"+suffix, "tpl-worker-"+suffix, crew.skill.Name
	tpl := saveTemplateAs(t, "", "squad", crew.squadID, "Applied crew "+suffix).Template
	runtimeID := handlerTestRuntimeID(t)

	w, applied := applyTemplateAs(t, "", tpl.ID, map[string]any{"runtime_id": runtimeID, "model": "tpl-model"})
	if applied == nil {
		t.Fatalf("ApplyTemplate: %d %s", w.Code, w.Body.String())
	}
	lead2ID, worker2ID := applied.Agents[0].ID, applied.Agents[1].ID
	if applied.Kind != "squad" || applied.Squad == nil || applied.Squad.ID == "" || applied.Squad.Name != "Applied crew "+suffix ||
		applied.Agents[0] != (ApplyAgentResponse{Handle: leadName, ID: lead2ID, Name: leadName + "-2"}) ||
		applied.Agents[1] != (ApplyAgentResponse{Handle: workerName, ID: worker2ID, Name: workerName + "-2"}) {
		t.Fatalf("apply response: %+v", applied)
	}
	if len(applied.Skills) != 1 || applied.Skills[0] != (ApplySkillResponse{Name: skillName, Status: "reused"}) {
		t.Fatalf("skills of the apply response: %+v", applied.Skills)
	}
	wantNoticeCodes(t, applied.Notices, "skill_reused", "agent_renamed", "agent_renamed", "human_slot_skipped", "secret_fields_absent")
	if message := wantNoticeParams(t, applied.Notices, "skill_reused", map[string]any{"name": skillName})[0].Message; message != fmt.Sprintf("The existing skill %q was reused instead of creating the template's skill of the same name.", skillName) {
		t.Fatalf("message of the skill_reused notice: %q", message)
	}
	renamed := wantNoticeParams(t, applied.Notices, "agent_renamed",
		map[string]any{"from": leadName, "to": leadName + "-2"}, map[string]any{"from": workerName, "to": workerName + "-2"})
	if renamed[0].Message != fmt.Sprintf("The agent %q was created as %q because an agent with that name already exists in this workspace.", leadName, leadName+"-2") {
		t.Fatalf("message of the agent_renamed notice: %q", renamed[0].Message)
	}
	if message := wantNoticeParams(t, applied.Notices, "human_slot_skipped", map[string]any{"handle": "decision-maker", "role": "Decision Maker"})[0].Message; message != `The human slot "decision-maker" (Decision Maker) was not created: applying a template creates agents only.` {
		t.Fatalf("message of the human_slot_skipped notice: %q", message)
	}
	absent := wantNoticeParams(t, applied.Notices, "secret_fields_absent", map[string]any{"handle": workerName, "name": workerName, "fields": []string{"custom_env"}})[0]
	if absent.Message != fmt.Sprintf("The agent created for the template member %q (%q) is missing custom_env: the template does not carry these settings, so provide them before using the agent.", workerName, workerName) {
		t.Fatalf("message of the secret_fields_absent notice: %q", absent.Message)
	}

	lead, err := testHandler.Queries.GetAgent(ctx, parseUUID(lead2ID))
	if err != nil {
		t.Fatal(err)
	}
	worker, err := testHandler.Queries.GetAgent(ctx, parseUUID(worker2ID))
	if err != nil {
		t.Fatal(err)
	}
	for _, agent := range []db.Agent{lead, worker} {
		if uuidToString(agent.OwnerID) != testUserID || uuidToString(agent.RuntimeID) != runtimeID ||
			agent.Model.String != "tpl-model" || agent.MaxConcurrentTasks != agentconfig.DefaultMaxConcurrentTasks {
			t.Fatalf("agent %s is not bound as requested: owner %s runtime %s model %q", agent.Name,
				uuidToString(agent.OwnerID), uuidToString(agent.RuntimeID), agent.Model.String)
		}
		var permissionMode, visibility, customEnv, runtimeConfig string
		var sealedBytes int
		var mcpNull bool
		dbfx.QueryRow(t, `SELECT permission_mode, visibility, custom_env::text, COALESCE(octet_length(custom_env_sealed), 0),
			mcp_config IS NULL, runtime_config::text FROM agent WHERE id = $1`, agent.ID).Scan(
			&permissionMode, &visibility, &customEnv, &sealedBytes, &mcpNull, &runtimeConfig)
		if permissionMode != "private" || visibility != "private" || customEnv != "{}" || sealedBytes != 0 || !mcpNull || runtimeConfig != "{}" {
			t.Fatalf("agent %s must be private and carry no secret or runtime configuration: %s %s %s %d %v %s", agent.Name,
				permissionMode, visibility, customEnv, sealedBytes, mcpNull, runtimeConfig)
		}
	}
	if lead.AvatarUrl.String != "emoji:👑" || !worker.AvatarUrl.Valid || worker.AvatarUrl.String == "" ||
		worker.AvatarUrl.String == lead.AvatarUrl.String {
		t.Fatalf("avatars: lead %q, worker %q", lead.AvatarUrl.String, worker.AvatarUrl.String)
	}
	if lead.Instructions != "Delegate to [@"+workerName+"-2](mention://agent/"+worker2ID+") and follow [/"+skillName+"](slash://skill/"+uuidToString(crew.skill.ID)+")." {
		t.Fatalf("lead instructions: %q", lead.Instructions)
	}
	if worker.Instructions != "Follow [/"+skillName+"](slash://skill/"+uuidToString(crew.skill.ID)+") and report to [@"+leadName+"-2](mention://agent/"+lead2ID+")." {
		t.Fatalf("worker instructions: %q", worker.Instructions)
	}
	if prompts := templateStarterPrompts(t, worker2ID); len(prompts) != 1 || prompts[0] != "Plan the week with [@"+leadName+"-2](mention://agent/"+lead2ID+") using [/"+skillName+"](slash://skill/"+uuidToString(crew.skill.ID)+")." {
		t.Fatalf("worker conversation starters: %v", prompts)
	}
	if bound := templateBoundSkillIDs(t, worker2ID); len(bound) != 1 || bound[0] != uuidToString(crew.skill.ID) {
		t.Fatalf("skills bound to the new worker: %v", bound)
	}

	squad, err := testHandler.Queries.GetSquad(ctx, parseUUID(applied.Squad.ID))
	if err != nil {
		t.Fatal(err)
	}
	if uuidToString(squad.LeaderID) != lead2ID || squad.HandoffMode != "leader" || uuidToString(squad.CreatorID) != testUserID ||
		squad.Instructions != "Work flows from [@"+workerName+"-2](mention://agent/"+worker2ID+") to [@"+leadName+"-2](mention://agent/"+lead2ID+")." {
		t.Fatalf("created squad: %+v", squad)
	}
	members, err := testHandler.Queries.ListSquadMembers(ctx, squad.ID)
	if err != nil || len(members) != 2 {
		t.Fatalf("squad members: %v %v", members, err)
	}
	var sourceLeaderRole string
	dbfx.QueryRow(t, `SELECT role FROM squad_member WHERE squad_id = $1 AND member_id = $2`, crew.squadID, crew.leadID).Scan(&sourceLeaderRole)
	for _, m := range members {
		switch uuidToString(m.MemberID) {
		case lead2ID:
			if m.Role != sourceLeaderRole {
				t.Fatalf("the new leader has role %q, the source leader has %q", m.Role, sourceLeaderRole)
			}
		case worker2ID:
			if m.Role != "Principal Engineer" {
				t.Fatalf("the new worker has role %q", m.Role)
			}
		default:
			t.Fatalf("unexpected squad member %+v", m)
		}
	}

	refreshed, err := testHandler.templateSummary(ctx, parseUUID(testWorkspaceID), parseUUID(tpl.ID))
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.AppliedCount != 1 || !refreshed.LastAppliedAt.Valid {
		t.Fatalf("applied_count = %d, last_applied_at = %v", refreshed.AppliedCount, refreshed.LastAppliedAt)
	}
	var activitySquadID string
	dbfx.QueryRow(t, `SELECT details->>'squad_id' FROM activity_log
		WHERE workspace_id = $1 AND action = 'template_applied' AND details->>'template_id' = $2`, testWorkspaceID, tpl.ID).Scan(&activitySquadID)
	if activitySquadID != applied.Squad.ID {
		t.Fatalf("the activity entry names squad %s", activitySquadID)
	}

	w, _ = applyTemplateAs(t, "", tpl.ID, map[string]any{"runtime_id": runtimeID, "skill_conflict": "fail"})
	if body := wantTemplateError(t, w, http.StatusConflict, "skill_conflict", map[string]any{"name": skillName}); body.Error != fmt.Sprintf("The template's skill %q was not created because a skill with that name already exists in this workspace.", skillName) {
		t.Fatalf("message of the skill_conflict error: %q", body.Error)
	}
	if n := countSuffix(t, "agent", suffix); n != 4 {
		t.Fatalf("%d agents carry the suffix after the refused apply, want 4", n)
	}

	w, renamedApply := applyTemplateAs(t, "", tpl.ID, map[string]any{"runtime_id": runtimeID, "skill_conflict": "rename"})
	if renamedApply == nil {
		t.Fatalf("apply with skill_conflict=rename: %d %s", w.Code, w.Body.String())
	}
	if len(renamedApply.Skills) != 1 || renamedApply.Skills[0] != (ApplySkillResponse{Name: skillName + "-2", Status: "renamed"}) ||
		renamedApply.Agents[1].Name != workerName+"-3" {
		t.Fatalf("apply response of the renamed skill: %+v", renamedApply)
	}
	if message := wantNoticeParams(t, renamedApply.Notices, "skill_renamed", map[string]any{"from": skillName, "to": skillName + "-2"})[0].Message; message != fmt.Sprintf("The skill %q was created as %q because a skill with that name already exists in this workspace.", skillName, skillName+"-2") {
		t.Fatalf("message of the skill_renamed notice: %q", message)
	}
	if bound := templateBoundSkillIDs(t, renamedApply.Agents[1].ID); len(bound) != 1 || bound[0] == uuidToString(crew.skill.ID) {
		t.Fatalf("skills bound to the new worker: %v", bound)
	}
	if n := countSuffix(t, "skill", suffix); n != 2 {
		t.Fatalf("%d skills carry the suffix after the renamed apply, want 2", n)
	}
}

func TestApplyTemplate_CreatesSkillsAndRollsBackOnFailure(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	ctx := t.Context()
	leadName, workerName, skillName := "tpl-fresh-"+suffix, "tpl-fresh-worker-"+suffix, "tpl-fresh-skill-"+suffix
	createHandlerTestAgent(t, leadName, nil)
	pkg := templateZip(t, squadpack.Blueprint{
		Slug: "fresh", Name: "Fresh " + suffix, Description: "A fresh crew.", HandoffMode: "direct",
		Instructions: "Everyone follows $" + skillName + ".",
		Members: []squadpack.Member{
			{Kind: "agent", Handle: "fresh-lead", Name: leadName, Leader: true, Role: "Crew Lead", Instructions: "Lead with $" + skillName + ".",
				Skills: []string{"./skills/fresh-skill"}},
			{Kind: "agent", Handle: "fresh-worker", Name: workerName, Instructions: "Report to @fresh-lead.",
				Skills:               []string{"./skills/fresh-skill"},
				ConversationStarters: []squadpack.ConversationStarter{{Label: "Go", Prompt: "Start."}}},
			{Kind: "human", Handle: "approver", Role: "Decision Maker"},
		},
		Skills: []squadpack.BundledSkill{{
			Slug: "fresh-skill", Name: skillName, Description: "Fresh skill.", Content: "# Fresh\n",
			Files: []squadpack.SkillFile{{Path: "references/notes.md", Content: "Notes.\n"}},
		}},
	})
	w := importTemplateAs(t, "", pkg, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", w.Code, w.Body.String())
	}
	var imported TemplateMutationResponse
	decodeTemplateResponse(t, w, &imported)
	tpl := imported.Template
	if tpl.Kind != "squad" || tpl.Name != "Fresh "+suffix || tpl.Description != "A fresh crew." || tpl.SourceType != "file" ||
		tpl.MemberCount != 2 || tpl.SkillCount != 1 {
		t.Fatalf("imported template: %+v", tpl.TemplateSummaryResponse)
	}
	runtimeID := handlerTestRuntimeID(t)

	w, _ = applyTemplateAs(t, "", tpl.ID, map[string]any{"runtime_id": runtimeID, "agent_name_conflict": "fail"})
	if body := wantTemplateError(t, w, http.StatusConflict, "agent_name_conflict", map[string]any{"name": leadName}); body.Error != fmt.Sprintf("The template's agent %q was not created because an agent with that name already exists in this workspace.", leadName) {
		t.Fatalf("message of the agent_name_conflict error: %q", body.Error)
	}
	for table, want := range map[string]int{"agent": 1, "skill": 0, "squad": 0} {
		if n := countSuffix(t, table, suffix); n != want {
			t.Fatalf("%s rows carrying the suffix after the rolled-back apply = %d, want %d", table, n, want)
		}
	}

	w, applied := applyTemplateAs(t, "", tpl.ID, map[string]any{"runtime_id": runtimeID, "name": "Fresh crew " + suffix})
	if applied == nil {
		t.Fatalf("ApplyTemplate: %d %s", w.Code, w.Body.String())
	}
	if len(applied.Agents) != 2 || applied.Agents[0].Name != leadName+"-2" || applied.Agents[1].Name != workerName ||
		applied.Squad == nil || applied.Squad.Name != "Fresh crew "+suffix {
		t.Fatalf("apply response: %+v", applied)
	}
	if len(applied.Skills) != 1 || applied.Skills[0] != (ApplySkillResponse{Name: skillName, Status: "created"}) {
		t.Fatalf("skills of the apply response: %+v", applied.Skills)
	}
	wantNoticeCodes(t, applied.Notices, "agent_renamed", "human_slot_skipped")

	created, found, err := findTemplateSkill(ctx, testHandler.Queries, parseUUID(testWorkspaceID), skillName)
	if err != nil || !found {
		t.Fatalf("the bundled skill was not stored: found=%v err=%v", found, err)
	}
	bundled, err := squadpack.ParseZip(pkg)
	if err != nil {
		t.Fatal(err)
	}
	if created.Description != bundled.Blueprint.Skills[0].Description || created.Content != bundled.Blueprint.Skills[0].Content {
		t.Fatalf("stored skill: description %q content %q", created.Description, created.Content)
	}
	var fileContent string
	dbfx.QueryRow(t, `SELECT content FROM skill_file WHERE skill_id = $1 AND path = 'references/notes.md'`, uuidToString(created.ID)).Scan(&fileContent)
	if fileContent != "Notes.\n" {
		t.Fatalf("supporting file of the stored skill: %q", fileContent)
	}
	for _, agent := range applied.Agents {
		if bound := templateBoundSkillIDs(t, agent.ID); len(bound) != 1 || bound[0] != uuidToString(created.ID) {
			t.Fatalf("skills bound to %s: %v", agent.Name, bound)
		}
	}
	var leadInstructions string
	dbfx.QueryRow(t, `SELECT instructions FROM agent WHERE id = $1`, applied.Agents[0].ID).Scan(&leadInstructions)
	if leadInstructions != "Lead with [/"+skillName+"](slash://skill/"+uuidToString(created.ID)+")." {
		t.Fatalf("lead instructions: %q", leadInstructions)
	}
	worker, err := testHandler.Queries.GetAgent(ctx, parseUUID(applied.Agents[1].ID))
	if err != nil {
		t.Fatal(err)
	}
	if worker.Instructions != "Report to [@"+leadName+"-2](mention://agent/"+applied.Agents[0].ID+")." {
		t.Fatalf("worker instructions: %q", worker.Instructions)
	}
	if prompts := templateStarterPrompts(t, applied.Agents[1].ID); len(prompts) != 1 || prompts[0] != "Start." {
		t.Fatalf("worker conversation starters: %v", prompts)
	}
	var squadInstructions string
	dbfx.QueryRow(t, `SELECT instructions FROM squad WHERE id = $1`, applied.Squad.ID).Scan(&squadInstructions)
	if squadInstructions != "Everyone follows [/"+skillName+"](slash://skill/"+uuidToString(created.ID)+")." {
		t.Fatalf("squad instructions: %q", squadInstructions)
	}
}

func TestApplyTemplate_AgentTemplateCreatesOneAgent(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	pkg := templateZip(t, squadpack.Blueprint{
		Slug: "solo", Name: "Solo " + suffix, HandoffMode: "direct",
		Members: []squadpack.Member{{
			Kind: "agent", Handle: "solo", Name: "Solo " + suffix, Leader: true, Instructions: "Work alone. Ask @approver.",
		}},
	})
	w := importTemplateAs(t, "", pkg, map[string]string{"name": "Imported solo " + suffix})
	if w.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", w.Code, w.Body.String())
	}
	var imported TemplateMutationResponse
	decodeTemplateResponse(t, w, &imported)
	if imported.Template.Name != "Imported solo "+suffix {
		t.Fatalf("imported template: %+v", imported.Template.TemplateSummaryResponse)
	}

	w, applied := applyTemplateAs(t, "", imported.Template.ID, map[string]any{"runtime_id": handlerTestRuntimeID(t)})
	if applied == nil {
		t.Fatalf("ApplyTemplate without a name: %d %s", w.Code, w.Body.String())
	}
	if applied.Kind != "agent" || applied.Squad != nil || len(applied.Agents) != 1 ||
		applied.Agents[0] != (ApplyAgentResponse{Handle: "solo", ID: applied.Agents[0].ID, Name: "Imported solo " + suffix}) ||
		len(applied.Skills) != 0 || len(applied.Notices) != 0 {
		t.Fatalf("apply response: %+v", applied)
	}
	if strings.Contains(w.Body.String(), `"squad"`) {
		t.Fatalf("an agent template must not report a squad: %s", w.Body.String())
	}
	agent, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(applied.Agents[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	if agent.Instructions != "Work alone. Ask @approver." {
		t.Fatalf("instructions of the new agent: %q", agent.Instructions)
	}

	w, applied = applyTemplateAs(t, "", imported.Template.ID, map[string]any{
		"runtime_id": handlerTestRuntimeID(t), "name": "Renamed solo " + suffix,
	})
	if applied == nil {
		t.Fatalf("ApplyTemplate with a name: %d %s", w.Code, w.Body.String())
	}
	if applied.Agents[0].Name != "Renamed solo "+suffix {
		t.Fatalf("an apply request that names the agent created %q", applied.Agents[0].Name)
	}
	if n := countSuffix(t, "squad", suffix); n != 0 {
		t.Fatalf("applying an agent template created %d squads", n)
	}
}

func TestApplyTemplate_ChecksRuntimesBeforeWriting(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	leadName, workerName := "tpl-crew-lead-"+suffix, "tpl-crew-worker-"+suffix
	pkg := templateZip(t, squadpack.Blueprint{
		Slug: "crew", Name: "Crew " + suffix, HandoffMode: "leader",
		Members: []squadpack.Member{
			{Kind: "agent", Handle: "crew-lead", Name: "tpl-crew-lead-" + suffix},
			{Kind: "agent", Handle: "crew-worker", Name: "tpl-crew-worker-" + suffix},
		},
		Skills: []squadpack.BundledSkill{{Slug: "guide", Name: "tpl-guide-" + suffix, Content: "# Guide\n"}},
	})
	w := importTemplateAs(t, "", pkg, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", w.Code, w.Body.String())
	}
	var imported TemplateMutationResponse
	decodeTemplateResponse(t, w, &imported)
	tpl := imported.Template
	runtimeID := handlerTestRuntimeID(t)
	runtimeOwner := createPlainMember(t, "tpl-runtime-owner-"+suffix+"@multica.test")
	privateRuntime := dbfx.Runtime(t, "tpl-private-runtime-"+suffix, testutil.Cols{"owner_id": runtimeOwner})
	otherWorkspace := dbfx.Workspace(t, "Other "+suffix, "tpl-other-"+suffix)
	foreignRuntime := dbfx.Runtime(t, "tpl-foreign-runtime-"+suffix, testutil.Cols{"workspace_id": otherWorkspace})

	cases := []struct {
		name    string
		body    map[string]any
		status  int
		code    string
		params  map[string]any
		message string
	}{
		{"no runtime", map[string]any{}, http.StatusBadRequest, "runtime_required",
			map[string]any{"handles": []string{"crew-lead", "crew-worker"}, "names": []string{leadName, workerName}},
			fmt.Sprintf(`A runtime is required for the template members "crew-lead" (%q) and "crew-worker" (%q).`, leadName, workerName)},
		{"no runtime for one member", map[string]any{
			"bindings": []map[string]any{{"handle": "crew-lead", "runtime_id": runtimeID}},
		}, http.StatusBadRequest, "runtime_required", map[string]any{"handles": []string{"crew-worker"}, "names": []string{workerName}},
			fmt.Sprintf(`A runtime is required for the template member "crew-worker" (%q).`, workerName)},
		{"binding for an unknown handle", map[string]any{
			"runtime_id": runtimeID, "bindings": []map[string]any{{"handle": "nobody", "runtime_id": runtimeID}},
		}, http.StatusBadRequest, "template_invalid", map[string]any{"handle": "nobody"},
			`The bindings name the handle "nobody", which is not an agent member of the template.`},
		{"malformed runtime id", map[string]any{"runtime_id": "not-a-uuid"}, http.StatusBadRequest, "", nil,
			`The runtime ID "not-a-uuid" is not valid.`},
		{"private runtime of another member", map[string]any{
			"runtime_id": runtimeID,
			"bindings":   []map[string]any{{"handle": "crew-worker", "runtime_id": privateRuntime}},
		}, http.StatusForbidden, "runtime_not_usable", map[string]any{"handle": "crew-worker", "name": workerName},
			fmt.Sprintf(`The template member "crew-worker" (%q) cannot use the runtime %s because you do not have access to it.`, workerName, privateRuntime)},
		{"runtime of another workspace", map[string]any{"runtime_id": foreignRuntime}, http.StatusForbidden, "runtime_not_usable", map[string]any{"handle": "crew-lead", "name": leadName},
			fmt.Sprintf(`The template member "crew-lead" (%q) cannot use the runtime %s because it is not available in this workspace.`, leadName, foreignRuntime)},
		{"runtime that does not exist", map[string]any{"runtime_id": uuid.NewString()}, http.StatusForbidden, "runtime_not_usable", map[string]any{"handle": "crew-lead", "name": leadName}, ""},
		{"unknown skill strategy", map[string]any{"runtime_id": runtimeID, "skill_conflict": "overwrite"}, http.StatusBadRequest, "", nil,
			"skill_conflict must be one of: reuse, rename, fail"},
		{"unknown agent name strategy", map[string]any{"runtime_id": runtimeID, "agent_name_conflict": "skip"}, http.StatusBadRequest, "", nil,
			"agent_name_conflict must be one of: rename, fail"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := templateCall(t, testHandler.ApplyTemplate, "", http.MethodPost, "/api/templates/apply", tc.body, map[string]string{"id": tpl.ID})
			body := wantTemplateError(t, w, tc.status, tc.code, tc.params)
			if tc.message != "" && body.Error != tc.message {
				t.Fatalf("error message = %q, want %q", body.Error, tc.message)
			}
		})
	}
	for table, want := range map[string]int{"agent": 0, "skill": 0, "squad": 0} {
		if n := countSuffix(t, table, suffix); n != want {
			t.Fatalf("%s rows carrying the suffix after the refused applies = %d, want %d", table, n, want)
		}
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM activity_log WHERE workspace_id = $1 AND action = 'template_applied' AND details->>'template_id' = $2`,
		testWorkspaceID, tpl.ID); n != 0 {
		t.Fatalf("the refused applications were counted %d times", n)
	}

	secondRuntime := dbfx.Runtime(t, "tpl-second-runtime-"+suffix)
	w, applied := applyTemplateAs(t, "", tpl.ID, map[string]any{
		"runtime_id": runtimeID,
		"bindings":   []map[string]any{{"handle": "crew-worker", "runtime_id": secondRuntime, "model": "worker-model"}},
	})
	if applied == nil {
		t.Fatalf("ApplyTemplate: %d %s", w.Code, w.Body.String())
	}
	lead, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(applied.Agents[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	worker, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(applied.Agents[1].ID))
	if err != nil {
		t.Fatal(err)
	}
	if uuidToString(lead.RuntimeID) != runtimeID || lead.Model.Valid ||
		uuidToString(worker.RuntimeID) != secondRuntime || worker.Model.String != "worker-model" {
		t.Fatalf("bindings: lead runtime %s model %q, worker runtime %s model %q",
			uuidToString(lead.RuntimeID), lead.Model.String, uuidToString(worker.RuntimeID), worker.Model.String)
	}
	if len(applied.Skills) != 1 || applied.Skills[0] != (ApplySkillResponse{Name: "tpl-guide-" + suffix, Status: "created"}) {
		t.Fatalf("skills of the apply response: %+v", applied.Skills)
	}

	w, byBindings := applyTemplateAs(t, "", tpl.ID, map[string]any{
		"bindings": []map[string]any{
			{"handle": "crew-lead", "runtime_id": secondRuntime},
			{"handle": "crew-worker", "runtime_id": runtimeID, "model": "worker-model"},
		},
	})
	if byBindings == nil {
		t.Fatalf("ApplyTemplate with a binding for every member: %d %s", w.Code, w.Body.String())
	}
	boundLead, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(byBindings.Agents[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	boundWorker, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(byBindings.Agents[1].ID))
	if err != nil {
		t.Fatal(err)
	}
	if uuidToString(boundLead.RuntimeID) != secondRuntime || boundLead.Model.Valid ||
		uuidToString(boundWorker.RuntimeID) != runtimeID || boundWorker.Model.String != "worker-model" {
		t.Fatalf("bindings without a top-level runtime: lead runtime %s model %q, worker runtime %s model %q",
			uuidToString(boundLead.RuntimeID), boundLead.Model.String, uuidToString(boundWorker.RuntimeID), boundWorker.Model.String)
	}
	wantNoticeCodes(t, applied.Notices, "leader_defaulted")
	if message := wantNoticeParams(t, applied.Notices, "leader_defaulted", map[string]any{"handle": "crew-lead", "name": leadName})[0].Message; message != fmt.Sprintf("No agent member is marked as the leader, so the first agent member %q (%q) leads the new squad.", "crew-lead", leadName) {
		t.Fatalf("message of the leader_defaulted notice: %q", message)
	}
}

func TestApplyTemplate_ReportsASkillItCannotImport(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	skillURL := "https://example.com/" + suffix + "/skill"
	pkg := templateZip(t, squadpack.Blueprint{
		Slug: "solo", Name: "Linked " + suffix, HandoffMode: "direct",
		Members: []squadpack.Member{{
			Kind: "agent", Handle: "solo", Name: "tpl-linked-" + suffix, Leader: true, Skills: []string{skillURL},
		}},
	})
	w := importTemplateAs(t, "", pkg, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", w.Code, w.Body.String())
	}
	var imported TemplateMutationResponse
	decodeTemplateResponse(t, w, &imported)
	if imported.Template.SkillCount != 1 || len(imported.Template.Preview.Skills) != 1 ||
		imported.Template.Preview.Skills[0] != (TemplatePreviewSkillResponse{Name: "skill", Source: "url"}) {
		t.Fatalf("the referenced skill in the preview: %+v", imported.Template.Preview.Skills)
	}

	w = templateCall(t, testHandler.ApplyTemplate, "", http.MethodPost, "/api/templates/apply",
		map[string]any{"runtime_id": handlerTestRuntimeID(t)}, map[string]string{"id": imported.Template.ID})
	if body := wantTemplateError(t, w, http.StatusUnprocessableEntity, "", nil); !strings.Contains(body.Error, skillURL) {
		t.Fatalf("apply with a skill from an unsupported host: %d %s", w.Code, w.Body.String())
	}
	if n := countSuffix(t, "agent", suffix); n != 0 {
		t.Fatalf("%d agents were created by the refused apply", n)
	}
}

func TestTemplate_ListDetailUpdateAndDeletePermissions(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	creator := createPlainMember(t, "tpl-creator-"+suffix+"@multica.test")
	stranger := createPlainMember(t, "tpl-stranger-"+suffix+"@multica.test")
	guest := dbfx.User(t, "Guest "+suffix, "tpl-guest-"+suffix+"@multica.test")
	dbfx.Member(t, testWorkspaceID, guest, "guest")
	agentID := createHandlerTestAgent(t, "tpl-shared-"+suffix, nil)
	leaderID := createHandlerTestAgent(t, "tpl-shared-lead-"+suffix, nil)
	squad := createSquadAs(t, "", "tpl-shared-squad-"+suffix, leaderID)

	agentTemplate := saveTemplateAs(t, creator, "agent", agentID, "Agent template "+suffix).Template
	if name := templatePackageName(t, agentTemplate.ID); name != "Agent template "+suffix {
		t.Fatalf("a template named unlike its source carries %q in its package", name)
	}
	squadTemplate := saveTemplateAs(t, creator, "squad", squad.ID, "Squad template "+suffix).Template
	otherWorkspace := dbfx.Workspace(t, "Other "+suffix, "tpl-elsewhere-"+suffix)
	foreignID := dbfx.Insert(t, "workspace_template", testutil.Cols{
		"id": testutil.Raw("gen_random_uuid()"), "workspace_id": otherWorkspace, "kind": "squad", "name": "Elsewhere " + suffix,
		"source_type": "file", "package": []byte("PK\x03\x04"), "package_digest": "x", "size_bytes": 4, "created_by": testUserID,
	})

	w := templateCall(t, testHandler.ListTemplates, creator, http.MethodGet, "/api/templates", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("ListTemplates: %d %s", w.Code, w.Body.String())
	}
	var listed []TemplateSummaryResponse
	decodeTemplateResponse(t, w, &listed)
	ids := make([]string, 0, len(listed))
	for _, summary := range listed {
		ids = append(ids, summary.ID)
	}
	if !slices.Contains(ids, agentTemplate.ID) || !slices.Contains(ids, squadTemplate.ID) || slices.Contains(ids, foreignID) {
		t.Fatalf("templates listed: %v", ids)
	}
	for _, summary := range listed {
		if summary.ID == agentTemplate.ID && (summary.CreatedBy.ID != creator || summary.CreatedBy.Name == "") {
			t.Fatalf("creator of the listed agent template: %+v", summary.CreatedBy)
		}
	}

	ids = templateListIDs(t, templateCall(t, testHandler.ListTemplates, creator, http.MethodGet, "/api/templates?kind=agent", nil, nil))
	if !slices.Contains(ids, agentTemplate.ID) || slices.Contains(ids, squadTemplate.ID) {
		t.Fatalf("templates listed with kind=agent: %v", ids)
	}
	w = templateCall(t, testHandler.ListTemplates, creator, http.MethodGet, "/api/templates?kind=project", nil, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("kind=project: %d %s", w.Code, w.Body.String())
	}
	w = templateCall(t, testHandler.ListTemplates, guest, http.MethodGet, "/api/templates", nil, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("a guest listing templates: %d %s", w.Code, w.Body.String())
	}

	w = templateCall(t, testHandler.GetTemplate, stranger, http.MethodGet, "/api/templates/x", nil, map[string]string{"id": agentTemplate.ID})
	if w.Code != http.StatusOK {
		t.Fatalf("GetTemplate: %d %s", w.Code, w.Body.String())
	}
	var detail TemplateDetailResponse
	decodeTemplateResponse(t, w, &detail)
	if detail.Name != "Agent template "+suffix || len(detail.Preview.Members) != 1 {
		t.Fatalf("detail: %+v", detail)
	}
	for _, id := range []string{uuid.NewString(), foreignID} {
		w = templateCall(t, testHandler.GetTemplate, "", http.MethodGet, "/api/templates/x", nil, map[string]string{"id": id})
		if w.Code != http.StatusNotFound {
			t.Fatalf("GetTemplate %s: %d, want 404: %s", id, w.Code, w.Body.String())
		}
	}
	w = templateCall(t, testHandler.GetTemplate, "", http.MethodGet, "/api/templates/x", nil, map[string]string{"id": "not-a-uuid"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("GetTemplate with a malformed id: %d", w.Code)
	}

	w = templateCall(t, testHandler.UpdateTemplate, stranger, http.MethodPatch, "/api/templates/x", map[string]any{"name": "Hijacked"}, map[string]string{"id": agentTemplate.ID})
	if w.Code != http.StatusForbidden {
		t.Fatalf("a stranger renaming the template: %d %s", w.Code, w.Body.String())
	}
	w = templateCall(t, testHandler.DeleteTemplate, stranger, http.MethodDelete, "/api/templates/x", nil, map[string]string{"id": agentTemplate.ID})
	if w.Code != http.StatusForbidden {
		t.Fatalf("a stranger deleting the template: %d %s", w.Code, w.Body.String())
	}

	admin := dbfx.User(t, "Admin "+suffix, "tpl-admin-"+suffix+"@multica.test")
	dbfx.Member(t, testWorkspaceID, admin, "admin")
	w = templateCall(t, testHandler.UpdateTemplate, admin, http.MethodPatch, "/api/templates/x", map[string]any{"description": "Edited by an admin."},
		map[string]string{"id": squadTemplate.ID})
	if w.Code != http.StatusOK {
		t.Fatalf("an admin editing the template of another member: %d %s", w.Code, w.Body.String())
	}
	w = templateCall(t, testHandler.DeleteTemplate, admin, http.MethodDelete, "/api/templates/x", nil, map[string]string{"id": squadTemplate.ID})
	if w.Code != http.StatusNoContent {
		t.Fatalf("an admin deleting the template of another member: %d %s", w.Code, w.Body.String())
	}

	w = importTemplateAs(t, stranger, templateZip(t, squadpack.Blueprint{
		Slug: "solo", Name: "Member import " + suffix, HandoffMode: "direct",
		Members: []squadpack.Member{{Kind: "agent", Handle: "solo", Name: "Member import " + suffix, Leader: true, Instructions: "Work alone."}},
	}), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("a plain member importing a template: %d %s", w.Code, w.Body.String())
	}
	var imported TemplateMutationResponse
	decodeTemplateResponse(t, w, &imported)
	if imported.Template.CreatedBy.ID != stranger {
		t.Fatalf("the creator of a template a plain member imported: %+v", imported.Template.CreatedBy)
	}
	exported := templateCall(t, testHandler.ExportTemplate, stranger, http.MethodGet, "/api/templates/x/export", nil, map[string]string{"id": imported.Template.ID})
	if exported.Code != http.StatusOK || exported.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("a plain member exporting a template: %d %v", exported.Code, exported.Header())
	}
	publicRuntime := dbfx.Runtime(t, "tpl-public-runtime-"+suffix, testutil.Cols{"visibility": "public"})
	w, applied := applyTemplateAs(t, stranger, imported.Template.ID, map[string]any{"runtime_id": publicRuntime})
	if applied == nil || len(applied.Agents) != 1 {
		t.Fatalf("a plain member applying a template: %d %s", w.Code, w.Body.String())
	}
	if owner, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(applied.Agents[0].ID)); err != nil || uuidToString(owner.OwnerID) != stranger {
		t.Fatalf("the agent a plain member created by applying a template: %+v %v", owner, err)
	}

	w = templateCall(t, testHandler.UpdateTemplate, creator, http.MethodPatch, "/api/templates/x", map[string]any{
		"name": "Renamed: template " + suffix, "description": "Edited.",
	}, map[string]string{"id": agentTemplate.ID})
	if w.Code != http.StatusOK {
		t.Fatalf("the creator renaming the template: %d %s", w.Code, w.Body.String())
	}
	var updated TemplateSummaryResponse
	decodeTemplateResponse(t, w, &updated)
	if updated.Name != "Renamed: template "+suffix || updated.Description != "Edited." || updated.Kind != "agent" || updated.MemberCount != 1 {
		t.Fatalf("updated template: %+v", updated)
	}
	ew := templateCall(t, testHandler.ExportTemplate, "", http.MethodGet, "/api/templates/x/export", nil, map[string]string{"id": agentTemplate.ID})
	parsed, err := squadpack.ParseZip(ew.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Blueprint.Name != "Renamed: template "+suffix {
		t.Fatalf("the package of the renamed template carries the name %q", parsed.Blueprint.Name)
	}
	if int32(ew.Body.Len()) != updated.SizeBytes {
		t.Fatalf("size_bytes = %d after the rename, the package has %d bytes", updated.SizeBytes, ew.Body.Len())
	}
	var digest string
	dbfx.QueryRow(t, `SELECT package_digest FROM workspace_template WHERE id = $1`, agentTemplate.ID).Scan(&digest)
	if digest != packageDigest(ew.Body.Bytes()) {
		t.Fatalf("package_digest = %s after the rename, the package hashes to %s", digest, packageDigest(ew.Body.Bytes()))
	}
	var touched bool
	dbfx.QueryRow(t, `SELECT updated_at > created_at FROM workspace_template WHERE id = $1`, agentTemplate.ID).Scan(&touched)
	if !touched {
		t.Fatal("the update left updated_at unchanged")
	}
	w = templateCall(t, testHandler.UpdateTemplate, creator, http.MethodPatch, "/api/templates/x", map[string]any{"description": "Only edited."}, map[string]string{"id": agentTemplate.ID})
	decodeTemplateResponse(t, w, &updated)
	if updated.Name != "Renamed: template "+suffix || updated.Description != "Only edited." {
		t.Fatalf("a partial update changed other fields: %+v", updated)
	}
	var after string
	dbfx.QueryRow(t, `SELECT package_digest FROM workspace_template WHERE id = $1`, agentTemplate.ID).Scan(&after)
	if after != digest {
		t.Fatalf("an update of the description alone changed the package digest from %s to %s", digest, after)
	}
	w = templateCall(t, testHandler.UpdateTemplate, creator, http.MethodPatch, "/api/templates/x", map[string]any{"name": "   "}, map[string]string{"id": agentTemplate.ID})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("an empty name: %d %s", w.Code, w.Body.String())
	}

	w = templateCall(t, testHandler.DeleteTemplate, "", http.MethodDelete, "/api/templates/x", nil, map[string]string{"id": agentTemplate.ID})
	if w.Code != http.StatusNoContent {
		t.Fatalf("an owner deleting the template: %d %s", w.Code, w.Body.String())
	}
	w = templateCall(t, testHandler.GetTemplate, creator, http.MethodGet, "/api/templates/x", nil, map[string]string{"id": agentTemplate.ID})
	if w.Code != http.StatusNotFound {
		t.Fatalf("the deleted template: %d", w.Code)
	}
	w = templateCall(t, testHandler.DeleteTemplate, creator, http.MethodDelete, "/api/templates/x", nil, map[string]string{"id": agentTemplate.ID})
	if w.Code != http.StatusNotFound {
		t.Fatalf("deleting the deleted template: %d", w.Code)
	}
	if _, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(agentID)); err != nil {
		t.Fatalf("deleting a template must leave the agent it was saved from alone: %v", err)
	}
}

func TestTemplate_KeepLinksPortableAcrossSaveApplyAndSave(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	leadName, workerName, skillName := "Bot [TF] "+suffix, "Worker (dev) "+suffix, "deploy [prod] (us) "+suffix
	leadID := createHandlerTestAgent(t, leadName, nil)
	workerID := createHandlerTestAgent(t, workerName, nil)
	skill := templateSkill(t, skillName, "Deploy with care.\n", "workspace")
	templateBindSkill(t, workerID, skill)
	dbfx.Exec(t, `UPDATE agent SET instructions = $2 WHERE id = $1`, leadID,
		"Delegate to [@"+templateEditorLabel(workerName)+"](mention://agent/"+workerID+") and follow [/"+
			templateEditorLabel(skillName)+"](slash://skill/"+uuidToString(skill.ID)+").")
	dbfx.Exec(t, `UPDATE agent SET instructions = $2 WHERE id = $1`, workerID,
		"Report to [@"+templateEditorLabel(leadName)+"](mention://agent/"+leadID+").")
	squad := createSquadAs(t, "", "tpl-bracket-crew-"+suffix, leadID)
	templateAddSquadMember(t, squad.ID, map[string]any{"member_type": "agent", "member_id": workerID, "role": "Engineer"})

	saved := saveTemplateAs(t, "", "squad", squad.ID, "Bracket crew "+suffix)
	w, applied := applyTemplateAs(t, "", saved.Template.ID, map[string]any{"runtime_id": handlerTestRuntimeID(t)})
	if applied == nil || applied.Squad == nil {
		t.Fatalf("ApplyTemplate: %d %s", w.Code, w.Body.String())
	}
	lead, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(applied.Agents[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	wantInstructions := "Delegate to [@Worker \\(dev\\) " + suffix + "-2](mention://agent/" + applied.Agents[1].ID + ") and " +
		"follow [/deploy \\[prod\\] \\(us\\) " + suffix + "](slash://skill/" + uuidToString(skill.ID) + ")."
	if lead.Instructions != wantInstructions {
		t.Fatalf("instructions of the applied leader:\n got: %q\nwant: %q", lead.Instructions, wantInstructions)
	}
	worker, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(applied.Agents[1].ID))
	if err != nil {
		t.Fatal(err)
	}
	if worker.Instructions != "Report to [@Bot \\[TF\\] "+suffix+"-2](mention://agent/"+applied.Agents[0].ID+")." {
		t.Fatalf("instructions of the applied worker: %q", worker.Instructions)
	}

	resaved := saveTemplateAs(t, "", "squad", applied.Squad.ID, "")
	if resaved.Template.MemberCount != 2 || resaved.Template.SkillCount != 1 {
		t.Fatalf("the template saved from the applied squad: %+v", resaved.Template.TemplateSummaryResponse)
	}
	ew := templateCall(t, testHandler.ExportTemplate, "", http.MethodGet, "/api/templates/x/export", nil, map[string]string{"id": resaved.Template.ID})
	files := readZipMap(t, ew.Body.Bytes())
	for name, content := range files {
		for _, leak := range []string{"mention://", "slash://", leadID, workerID, applied.Agents[0].ID, applied.Agents[1].ID, uuidToString(skill.ID)} {
			if strings.Contains(content, leak) {
				t.Errorf("%s in the package saved after the application carries %q:\n%s", name, leak, content)
			}
		}
	}
	parsed, err := squadpack.ParseZip(ew.Body.Bytes())
	if err != nil {
		t.Fatalf("parse the package saved after the application: %v", err)
	}
	members := parsed.Blueprint.Members
	if len(members) != 2 || members[0].Instructions != "Delegate to @"+members[1].Handle+" and follow $"+skillName+"." ||
		members[1].Instructions != "Report to @"+members[0].Handle+"." {
		t.Fatalf("instructions in the package saved after the application: %+v", members)
	}
}

func TestApplyTemplate_RefusesQoderCloudRuntimes(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	skillURL := "https://example.com/" + suffix + "/skill"
	crew := importTemplateAs(t, "", templateZip(t, squadpack.Blueprint{
		Slug: "crew", Name: "Qoder crew " + suffix, HandoffMode: "direct",
		Members: []squadpack.Member{
			{Kind: "agent", Handle: "skilled", Name: "tpl-qoder-skilled-" + suffix, Leader: true, Skills: []string{"./skills/guide", skillURL}},
			{Kind: "agent", Handle: "plain", Name: "tpl-qoder-plain-" + suffix},
		},
		Skills: []squadpack.BundledSkill{{Slug: "guide", Name: "tpl-qoder-guide-" + suffix, Content: "# Guide\n"}},
	}), nil)
	if crew.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", crew.Code, crew.Body.String())
	}
	var imported TemplateMutationResponse
	decodeTemplateResponse(t, crew, &imported)
	solo := importTemplateAs(t, "", templateZip(t, squadpack.Blueprint{
		Slug: "solo", Name: "Qoder solo " + suffix, HandoffMode: "direct",
		Members: []squadpack.Member{{Kind: "agent", Handle: "solo", Name: "tpl-qoder-solo-" + suffix, Leader: true}},
	}), nil)
	if solo.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", solo.Code, solo.Body.String())
	}
	var soloTemplate TemplateMutationResponse
	decodeTemplateResponse(t, solo, &soloTemplate)

	qoder := dbfx.Runtime(t, "tpl-qoder-runtime-"+suffix, testutil.Cols{"provider": "qoder_cloud"})
	runtimeID := handlerTestRuntimeID(t)
	names := map[string]string{"solo": "tpl-qoder-solo-" + suffix, "skilled": "tpl-qoder-skilled-" + suffix, "plain": "tpl-qoder-plain-" + suffix}
	refusal := func(runtime, handle, name string) string {
		return fmt.Sprintf("The template member %q (%q) cannot use the runtime %s because applying a template does not support Qoder Cloud runtimes; choose another runtime.", handle, name, runtime)
	}
	cases := []struct {
		name       string
		templateID string
		body       map[string]any
		handle     string
		runtime    string
	}{
		{"the top-level runtime for a member without skills and model", soloTemplate.Template.ID,
			map[string]any{"runtime_id": qoder}, "solo", qoder},
		{"the top-level runtime for every member", imported.Template.ID,
			map[string]any{"runtime_id": qoder}, "skilled", qoder},
		{"the binding of the second member", imported.Template.ID,
			map[string]any{"runtime_id": runtimeID, "bindings": []map[string]any{{"handle": "plain", "runtime_id": qoder}}}, "plain", qoder},
		{"the binding of the first member", imported.Template.ID,
			map[string]any{"runtime_id": runtimeID, "bindings": []map[string]any{{"handle": "skilled", "runtime_id": qoder}}}, "skilled", qoder},
		{"the top-level runtime that one member escapes", imported.Template.ID,
			map[string]any{"runtime_id": qoder, "bindings": []map[string]any{{"handle": "skilled", "runtime_id": runtimeID}}}, "plain", qoder},
		{"a binding of every member to the same runtime", imported.Template.ID,
			map[string]any{"bindings": []map[string]any{{"handle": "skilled", "runtime_id": qoder}, {"handle": "plain", "runtime_id": qoder}}}, "skilled", qoder},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := templateCall(t, testHandler.ApplyTemplate, "", http.MethodPost, "/api/templates/apply", tc.body, map[string]string{"id": tc.templateID})
			body := wantTemplateError(t, w, http.StatusForbidden, "runtime_not_usable", map[string]any{"handle": tc.handle, "name": names[tc.handle]})
			if body.Error != refusal(tc.runtime, tc.handle, names[tc.handle]) {
				t.Fatalf("error message = %q, want %q", body.Error, refusal(tc.runtime, tc.handle, names[tc.handle]))
			}
		})
	}
	for table, want := range map[string]int{"agent": 0, "skill": 0, "squad": 0} {
		if n := countSuffix(t, table, suffix); n != want {
			t.Fatalf("%s rows carrying the suffix after the refused applies = %d, want %d", table, n, want)
		}
	}
	for _, id := range []string{imported.Template.ID, soloTemplate.Template.ID} {
		if n := dbfx.Count(t, `SELECT count(*) FROM activity_log WHERE workspace_id = $1 AND action = 'template_applied' AND details->>'template_id' = $2`,
			testWorkspaceID, id); n != 0 {
			t.Fatalf("the refused applications of template %s were counted %d times", id, n)
		}
	}
}

func TestApplyTemplate_SettlesSkillNamesForTheApplier(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	skillName := "tpl-applier-skill-" + suffix
	existing := templateSkill(t, skillName, "Owner only.\n", "members")
	applier := createPlainMember(t, "tpl-applier-"+suffix+"@multica.test")
	publicRuntime := dbfx.Runtime(t, "tpl-applier-runtime-"+suffix, testutil.Cols{"visibility": "public"})
	w := importTemplateAs(t, "", templateZip(t, squadpack.Blueprint{
		Slug: "solo", Name: "Applier " + suffix, HandoffMode: "direct",
		Members: []squadpack.Member{{
			Kind: "agent", Handle: "solo", Name: "tpl-applied-" + suffix, Leader: true, Skills: []string{"./skills/guide"},
		}},
		Skills: []squadpack.BundledSkill{{Slug: "guide", Name: skillName, Content: "# Guide\n"}},
	}), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", w.Code, w.Body.String())
	}
	var imported TemplateMutationResponse
	decodeTemplateResponse(t, w, &imported)

	w, applied := applyTemplateAs(t, applier, imported.Template.ID, map[string]any{"runtime_id": publicRuntime})
	if applied == nil {
		t.Fatalf("ApplyTemplate by a member who cannot see the skill of the same name: %d %s", w.Code, w.Body.String())
	}
	if len(applied.Skills) != 1 || applied.Skills[0] != (ApplySkillResponse{Name: skillName + "-2", Status: "renamed"}) {
		t.Fatalf("skills of the apply response: %+v", applied.Skills)
	}
	renamed := wantNoticeParams(t, applied.Notices, "skill_renamed", map[string]any{"from": skillName, "to": skillName + "-2"})[0]
	if renamed.Message != fmt.Sprintf("The skill %q was created as %q because a skill with that name already exists in this workspace.", skillName, skillName+"-2") {
		t.Fatalf("message of the skill_renamed notice: %q", renamed.Message)
	}
	if bound := templateBoundSkillIDs(t, applied.Agents[0].ID); len(bound) != 1 || bound[0] == uuidToString(existing.ID) {
		t.Fatalf("skills bound to the new agent: %v", bound)
	}

	w, _ = applyTemplateAs(t, applier, imported.Template.ID, map[string]any{"runtime_id": publicRuntime, "skill_conflict": "fail"})
	wantTemplateError(t, w, http.StatusConflict, "skill_conflict", map[string]any{"name": skillName})
	if n := countSuffix(t, "skill", suffix); n != 2 {
		t.Fatalf("%d skills carry the suffix after the refused apply, want the owner's skill and the renamed one", n)
	}
}

func TestApplyTemplate_SettlesMemberNamesAgainstSystemAgents(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	memberName := "tpl-system-" + suffix
	systemID := dbfx.Agent(t, memberName, "", testutil.Cols{"kind": "system"})
	w := importTemplateAs(t, "", templateZip(t, squadpack.Blueprint{
		Slug: "solo", Name: "System name " + suffix, HandoffMode: "direct",
		Members: []squadpack.Member{{Kind: "agent", Handle: "solo", Name: memberName, Leader: true, Instructions: "Work alone."}},
	}), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", w.Code, w.Body.String())
	}
	var imported TemplateMutationResponse
	decodeTemplateResponse(t, w, &imported)
	runtimeID := handlerTestRuntimeID(t)

	w, applied := applyTemplateAs(t, "", imported.Template.ID, map[string]any{"runtime_id": runtimeID, "name": memberName})
	if applied == nil || len(applied.Agents) != 1 || applied.Agents[0].Name != memberName+"-2" {
		t.Fatalf("an application onto the name of a system agent: %d %s", w.Code, w.Body.String())
	}
	wantNoticeCodes(t, applied.Notices, "agent_renamed")
	wantNoticeParams(t, applied.Notices, "agent_renamed", map[string]any{"from": memberName, "to": memberName + "-2"})

	w, _ = applyTemplateAs(t, "", imported.Template.ID, map[string]any{"runtime_id": runtimeID, "name": memberName, "agent_name_conflict": "fail"})
	wantTemplateError(t, w, http.StatusConflict, "agent_name_conflict", map[string]any{"name": memberName})
	if n := countSuffix(t, "agent", suffix); n != 2 {
		t.Fatalf("%d agents carry the suffix after the refused apply, want the system agent and the renamed one", n)
	}
	if system, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(systemID)); err != nil || system.Kind != "system" || system.ArchivedAt.Valid {
		t.Fatalf("the system agent after the applications: %+v %v", system, err)
	}
}

func TestImportTemplate_RejectsALongPackageDescription(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	pkg := templateZip(t, squadpack.Blueprint{
		Slug: "solo", Name: "Described " + suffix, HandoffMode: "direct", Description: strings.Repeat("d", squadpack.MaxDescriptionLength+1),
		Members: []squadpack.Member{{Kind: "agent", Handle: "solo", Name: "Described " + suffix, Leader: true}},
	})
	w := importTemplateAs(t, "", pkg, nil)
	body := wantTemplateError(t, w, http.StatusBadRequest, "template_invalid", map[string]any{})
	if !strings.Contains(body.Error, fmt.Sprintf("SQUAD.md has a description longer than %d characters", squadpack.MaxDescriptionLength)) {
		t.Fatalf("error message of a package description beyond the limit: %q", body.Error)
	}
	if n := countSuffix(t, "workspace_template", suffix); n != 0 {
		t.Fatalf("%d templates were stored with a description beyond the limit", n)
	}
}

func TestCreateTemplate_RefusesASourceWithALongDescription(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	leaderID := createHandlerTestAgent(t, "tpl-long-description-"+suffix, nil)
	squad := createSquadAs(t, "", "tpl-long-description-squad-"+suffix, leaderID)
	dbfx.Exec(t, `UPDATE squad SET description = $2 WHERE id = $1`, squad.ID, strings.Repeat("d", squadpack.MaxDescriptionLength+1))

	w := templateCall(t, testHandler.CreateTemplate, "", http.MethodPost, "/api/templates", map[string]any{
		"kind": "squad", "source_id": squad.ID,
	}, nil)
	body := wantTemplateError(t, w, http.StatusBadRequest, "", nil)
	want := fmt.Sprintf("The description of the source squad is longer than %d characters, so it cannot be saved as a template.", squadpack.MaxDescriptionLength)
	if body.Error != want {
		t.Fatalf("error message = %q, want %q", body.Error, want)
	}
	if n := countSuffix(t, "workspace_template", suffix); n != 0 {
		t.Fatalf("%d templates were stored from the squad with the long description", n)
	}
}

func TestTemplate_RejectsPackagesThatCannotBeApplied(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	squadDoc := "---\nname: Invalid " + suffix + "\nmode: direct\nmembers:\n  - agent: ./agents/solo.md\n    handle: solo\n    leader: true\n---\n"
	memberDoc := "---\nname: tpl-invalid-" + suffix + "\ndescription: " + strings.Repeat("d", squadpack.MaxDescriptionLength+1) + "\n---\nWork.\n"
	w := importTemplateAs(t, "", templateRawZip(t, map[string]string{"SQUAD.md": squadDoc, "agents/solo.md": memberDoc}), nil)
	wantTemplateError(t, w, http.StatusBadRequest, "template_invalid", map[string]any{})

	memberDoc = "---\nname: tpl-invalid-" + suffix + "\n---\nWork.\n"
	w = importTemplateAs(t, "", templateRawZip(t, map[string]string{"SQUAD.md": squadDoc, "agents/solo.md": memberDoc, "skills/guide/b\xff.md": "Notes.\n"}), nil)
	wantTemplateError(t, w, http.StatusBadRequest, "template_invalid", map[string]any{})

	stored := dbfx.Insert(t, "workspace_template", testutil.Cols{
		"id": testutil.Raw("gen_random_uuid()"), "workspace_id": testWorkspaceID, "kind": "agent", "name": "Corrupt " + suffix,
		"source_type": "file", "package": []byte("PK\x03\x04corrupt"), "package_digest": "x", "size_bytes": 11, "created_by": testUserID,
	})
	trackTemplate(t, stored)
	wantTemplateError(t, templateCall(t, testHandler.GetTemplate, "", http.MethodGet, "/api/templates/x", nil, map[string]string{"id": stored}),
		http.StatusBadRequest, "template_invalid", map[string]any{})
	wantTemplateError(t, templateCall(t, testHandler.ApplyTemplate, "", http.MethodPost, "/api/templates/apply",
		map[string]any{"runtime_id": handlerTestRuntimeID(t)}, map[string]string{"id": stored}),
		http.StatusBadRequest, "template_invalid", map[string]any{})
	ew := templateCall(t, testHandler.ExportTemplate, "", http.MethodGet, "/api/templates/x/export", nil, map[string]string{"id": stored})
	if ew.Code != http.StatusOK || ew.Body.String() != "PK\x03\x04corrupt" {
		t.Fatalf("ExportTemplate of a stored package that cannot be parsed: %d %q", ew.Code, ew.Body.String())
	}
	if n := countSuffix(t, "agent", suffix); n != 0 {
		t.Fatalf("%d agents were created from packages that cannot be applied", n)
	}
}

func TestCreateTemplate_ReportsASourceBeyondThePackageLimits(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	agentID := createHandlerTestAgent(t, "tpl-crowded-"+suffix, nil)
	for i := 0; i <= squadpack.MaxPackageSkills; i++ {
		templateBindSkill(t, agentID, templateSkill(t, fmt.Sprintf("tpl-crowded-skill-%03d-%s", i, suffix), "Guide.\n", "workspace"))
	}
	w := templateCall(t, testHandler.CreateTemplate, "", http.MethodPost, "/api/templates", map[string]any{
		"kind": "agent", "source_id": agentID,
	}, nil)
	body := wantTemplateError(t, w, http.StatusRequestEntityTooLarge, "", nil)
	want := fmt.Sprintf("squad package exceeds a limit: %d skills, the limit is %d.", squadpack.MaxPackageSkills+1, squadpack.MaxPackageSkills)
	if body.Error != want {
		t.Fatalf("error message = %q, want %q", body.Error, want)
	}
	if n := countSuffix(t, "workspace_template", suffix); n != 0 {
		t.Fatalf("%d templates were stored beyond the package limits", n)
	}
}

// stubReferencedSkillDownloads replaces the download of the skills a template
// references by URL with one that needs no network: the skill at each URL in
// names is reported as imported, and the deadline of every call's context is
// recorded. It returns the recorded deadlines.
func stubReferencedSkillDownloads(t *testing.T, names map[string]string) *[]time.Time {
	t.Helper()
	deadlines := &[]time.Time{}
	previous := fetchReferencedSkillForTemplate
	fetchReferencedSkillForTemplate = func(ctx context.Context, rawURL string) (*importedSkill, error) {
		deadline, _ := ctx.Deadline()
		*deadlines = append(*deadlines, deadline)
		return &importedSkill{name: names[rawURL], description: "Imported from " + rawURL, content: "# " + names[rawURL] + "\n"}, nil
	}
	t.Cleanup(func() { fetchReferencedSkillForTemplate = previous })
	return deadlines
}

func TestApplyTemplate_ImportsReferencedSkillsUnderOneDeadline(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	first, second := "https://github.com/example/skills/tree/main/skills/first-"+suffix, "https://skills.sh/example/second-"+suffix
	firstName, secondName := "tpl-imported-first-"+suffix, "tpl-imported-second-"+suffix
	deadlines := stubReferencedSkillDownloads(t, map[string]string{first: firstName, second: secondName})
	w := importTemplateAs(t, "", templateZip(t, squadpack.Blueprint{
		Slug: "crew", Name: "Linked crew " + suffix, HandoffMode: "leader",
		Members: []squadpack.Member{
			{Kind: "agent", Handle: "lead", Name: "tpl-importing-" + suffix, Leader: true,
				Instructions: "Follow $" + firstName + " and $" + secondName + ".", Skills: []string{first, second}},
			{Kind: "human", Handle: "observer"},
		},
	}), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", w.Code, w.Body.String())
	}
	var imported TemplateMutationResponse
	decodeTemplateResponse(t, w, &imported)

	w, applied := applyTemplateAs(t, "", imported.Template.ID, map[string]any{"runtime_id": handlerTestRuntimeID(t)})
	if applied == nil {
		t.Fatalf("ApplyTemplate: %d %s", w.Code, w.Body.String())
	}
	if len(*deadlines) != 2 || !(*deadlines)[0].Equal((*deadlines)[1]) {
		t.Fatalf("the two downloads ran with the deadlines %v, want one deadline for both", *deadlines)
	}
	if len(applied.Skills) != 2 || applied.Skills[0] != (ApplySkillResponse{Name: firstName, Status: "created"}) ||
		applied.Skills[1] != (ApplySkillResponse{Name: secondName, Status: "created"}) {
		t.Fatalf("skills of the apply response: %+v", applied.Skills)
	}
	var links []string
	for _, name := range []string{firstName, secondName} {
		skill, found, err := findTemplateSkill(t.Context(), testHandler.Queries, parseUUID(testWorkspaceID), name)
		if err != nil || !found {
			t.Fatalf("the skill %s was not stored: found=%v err=%v", name, found, err)
		}
		links = append(links, "[/"+name+"](slash://skill/"+uuidToString(skill.ID)+")")
	}
	agent, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(applied.Agents[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	if agent.Instructions != "Follow "+links[0]+" and "+links[1]+"." {
		t.Fatalf("instructions of the new agent: %q", agent.Instructions)
	}
	if bound := templateBoundSkillIDs(t, applied.Agents[0].ID); len(bound) != 2 {
		t.Fatalf("skills bound to the new agent: %v", bound)
	}
	wantNoticeCodes(t, applied.Notices, "human_slot_skipped")
	slot := wantNoticeParams(t, applied.Notices, "human_slot_skipped", map[string]any{"handle": "observer", "role": "Member"})[0]
	if slot.Message != `The human slot "observer" (Member) was not created: applying a template creates agents only.` {
		t.Fatalf("message of the human_slot_skipped notice: %q", slot.Message)
	}
}

func TestApplyTemplate_RestoresTheLinksOfSkillsNamedWithASigil(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	bundledName, importedName := "$tpl-deploy-"+suffix, "/tpl-review-"+suffix
	review := "https://github.com/example/skills/tree/main/skills/review-" + suffix
	stubReferencedSkillDownloads(t, map[string]string{review: importedName})
	w := importTemplateAs(t, "", templateZip(t, squadpack.Blueprint{
		Slug: "solo", Name: "Sigil " + suffix, HandoffMode: "direct",
		Members: []squadpack.Member{{
			Kind: "agent", Handle: "solo", Name: "tpl-sigil-" + suffix, Leader: true,
			Instructions: "Use $tpl-deploy-" + suffix + " and $tpl-review-" + suffix + ".", Skills: []string{"./skills/deploy", review},
		}},
		Skills: []squadpack.BundledSkill{{Slug: "deploy", Name: bundledName, Content: "# Deploy\n"}},
	}), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", w.Code, w.Body.String())
	}
	var imported TemplateMutationResponse
	decodeTemplateResponse(t, w, &imported)

	w, applied := applyTemplateAs(t, "", imported.Template.ID, map[string]any{"runtime_id": handlerTestRuntimeID(t)})
	if applied == nil {
		t.Fatalf("ApplyTemplate: %d %s", w.Code, w.Body.String())
	}
	var links []string
	for _, name := range []string{bundledName, importedName} {
		skill, found, err := findTemplateSkill(t.Context(), testHandler.Queries, parseUUID(testWorkspaceID), name)
		if err != nil || !found {
			t.Fatalf("the skill %q was not stored: found=%v err=%v", name, found, err)
		}
		links = append(links, "[/"+name+"](slash://skill/"+uuidToString(skill.ID)+")")
	}
	agent, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(applied.Agents[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	if agent.Instructions != "Use "+links[0]+" and "+links[1]+"." {
		t.Fatalf("instructions of the new agent, whose skill tokens begin with the skill names' $ and /: %q", agent.Instructions)
	}
}

func TestTemplate_ReportsMembersByHandleAndByName(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	suffix := templateSuffix()
	zhang, li, wang := "张三", "李四", "王五"
	leadID := createHandlerTestAgent(t, zhang, nil)
	workerID := createHandlerTestAgent(t, li, nil)
	thirdID := createHandlerTestAgent(t, wang, nil)
	dbfx.Exec(t, `UPDATE agent SET custom_env = $2::jsonb WHERE id = $1`, workerID, `{"API_TOKEN":"tpl-secret-`+suffix+`"}`)
	squad := createSquadAs(t, "", "tpl-chinese-crew-"+suffix, leadID)
	templateAddSquadMember(t, squad.ID, map[string]any{"member_type": "agent", "member_id": workerID, "role": "Engineer"})
	templateAddSquadMember(t, squad.ID, map[string]any{"member_type": "agent", "member_id": thirdID, "role": "Engineer"})

	saved := saveTemplateAs(t, "", "squad", squad.ID, "")
	members := make([]string, 0, len(saved.Template.Preview.Members))
	for _, m := range saved.Template.Preview.Members {
		members = append(members, m.Handle+":"+m.Name)
	}
	if strings.Join(members, ",") != "agent:"+zhang+",agent-2:"+li+",agent-3:"+wang {
		t.Fatalf("handles and names of the members named in Chinese only: %v", members)
	}
	excluded := wantNoticeParams(t, saved.Notices, "secrets_excluded", map[string]any{"handle": "agent-2", "name": li, "fields": []string{"custom_env"}})[0]
	if excluded.Message != fmt.Sprintf("The source agent %q (%q) had custom_env configured; these settings are not part of the template and must be provided again after it is applied.", "agent-2", li) {
		t.Fatalf("message of the secrets_excluded notice: %q", excluded.Message)
	}

	first, second, third := "赵六", "钱七", "孙八"
	pkg, err := packTemplateZip(squadpack.Blueprint{
		Slug: "crew", Name: "tpl-chinese-package-" + suffix, HandoffMode: "leader",
		Members: []squadpack.Member{
			{Kind: "agent", Handle: "agent", Name: first, Instructions: "Work."},
			{Kind: "agent", Handle: "agent-2", Name: second, Instructions: "Work."},
			{Kind: "agent", Handle: "agent-3", Name: third, Instructions: "Work."},
		},
	}, []squadpack.SecretPresence{{Handle: "agent-2", SecretFields: []string{"custom_env"}}})
	if err != nil {
		t.Fatal(err)
	}
	imported := importTemplateAs(t, "", pkg, nil)
	if imported.Code != http.StatusCreated {
		t.Fatalf("ImportTemplate: %d %s", imported.Code, imported.Body.String())
	}
	var stored TemplateMutationResponse
	decodeTemplateResponse(t, imported, &stored)
	apply := func(body map[string]any) *httptest.ResponseRecorder {
		return templateCall(t, testHandler.ApplyTemplate, "", http.MethodPost, "/api/templates/apply", body, map[string]string{"id": stored.Template.ID})
	}

	body := wantTemplateError(t, apply(map[string]any{}), http.StatusBadRequest, "runtime_required",
		map[string]any{"handles": []string{"agent", "agent-2", "agent-3"}, "names": []string{first, second, third}})
	if body.Error != fmt.Sprintf(`A runtime is required for the template members "agent" (%q), "agent-2" (%q) and "agent-3" (%q).`, first, second, third) {
		t.Fatalf("error message = %q", body.Error)
	}
	runtimeID := handlerTestRuntimeID(t)
	body = wantTemplateError(t, apply(map[string]any{
		"bindings": []map[string]any{{"handle": "agent", "runtime_id": runtimeID}, {"handle": "agent-2", "runtime_id": runtimeID}},
	}), http.StatusBadRequest, "runtime_required", map[string]any{"handles": []string{"agent-3"}, "names": []string{third}})
	if body.Error != fmt.Sprintf(`A runtime is required for the template member "agent-3" (%q).`, third) {
		t.Fatalf("error message = %q", body.Error)
	}
	owner := createPlainMember(t, "tpl-chinese-owner-"+suffix+"@multica.test")
	privateRuntime := dbfx.Runtime(t, "tpl-chinese-private-"+suffix, testutil.Cols{"owner_id": owner})
	body = wantTemplateError(t, apply(map[string]any{
		"runtime_id": runtimeID, "bindings": []map[string]any{{"handle": "agent-2", "runtime_id": privateRuntime}},
	}), http.StatusForbidden, "runtime_not_usable", map[string]any{"handle": "agent-2", "name": second})
	if body.Error != fmt.Sprintf(`The template member "agent-2" (%q) cannot use the runtime %s because you do not have access to it.`, second, privateRuntime) {
		t.Fatalf("error message = %q", body.Error)
	}

	w, applied := applyTemplateAs(t, "", stored.Template.ID, map[string]any{"runtime_id": runtimeID})
	if applied == nil {
		t.Fatalf("ApplyTemplate: %d %s", w.Code, w.Body.String())
	}
	wantNoticeCodes(t, applied.Notices, "secret_fields_absent", "leader_defaulted")
	absent := wantNoticeParams(t, applied.Notices, "secret_fields_absent", map[string]any{"handle": "agent-2", "name": second, "fields": []string{"custom_env"}})[0]
	if absent.Message != fmt.Sprintf("The agent created for the template member %q (%q) is missing custom_env: the template does not carry these settings, so provide them before using the agent.", "agent-2", second) {
		t.Fatalf("message of the secret_fields_absent notice: %q", absent.Message)
	}
	leader := wantNoticeParams(t, applied.Notices, "leader_defaulted", map[string]any{"handle": "agent", "name": first})[0]
	if leader.Message != fmt.Sprintf("No agent member is marked as the leader, so the first agent member %q (%q) leads the new squad.", "agent", first) {
		t.Fatalf("message of the leader_defaulted notice: %q", leader.Message)
	}
}
