package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

const (
	templateTestSquadID   = "0193b0e1-7c2a-7d64-9f10-3a5c8b1e7a42"
	templateTestAgentID   = "0193b1f4-9d3b-7e85-a247-6f8a0b2c4d56"
	templateTestRuntimeID = "0193ab12-3456-7890-abcd-ef0123456789"
)

func templateTestSummary(id, kind, name string) map[string]any {
	return map[string]any{
		"id":              id,
		"kind":            kind,
		"name":            name,
		"description":     "A fixed line-up for review and delivery.",
		"source_type":     kind,
		"source_id":       nil,
		"source_name":     nil,
		"member_count":    2,
		"skill_count":     2,
		"size_bytes":      9183,
		"applied_count":   3,
		"created_by":      map[string]any{"id": "0192f8c9-1a2b-7c34-9d56-7e8f9a0b1c2d", "name": "Morgan"},
		"created_at":      "2026-12-20T03:11:00Z",
		"updated_at":      "2026-12-20T03:11:00Z",
		"last_applied_at": nil,
	}
}

func templateWriteJSON(t *testing.T, w http.ResponseWriter, status int, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

func templateDecodeJSON(t *testing.T, raw string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("decode JSON %q: %v", raw, err)
	}
	return v
}

func templateRunStdout(t *testing.T, run func() error) string {
	t.Helper()
	out, err := captureStdout(t, run)
	if err != nil {
		t.Fatalf("command failed: %v", err)
	}
	return out
}

func TestRunTemplateList(t *testing.T) {
	const stored = `[{"id":"` + templateTestSquadID + `","kind":"squad","name":"Delivery Squad","size_bytes":9183,"applied_count":3,"package_digest":"kept"}]`

	t.Run("table filtered by kind", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/templates" {
				t.Fatalf("request = %s %s, want GET /api/templates", r.Method, r.URL.Path)
			}
			if got := r.URL.Query().Get("kind"); got != "squad" {
				t.Fatalf("kind = %q, want squad", got)
			}
			if got := r.Header.Get("X-Workspace-ID"); got != "workspace-123" {
				t.Fatalf("X-Workspace-ID = %q, want workspace-123", got)
			}
			templateWriteJSON(t, w, http.StatusOK, []map[string]any{templateTestSummary(templateTestSquadID, "squad", "Delivery")})
		})
		cmd := newSquadTestCmd("list", map[string]string{"kind": "", "output": "table"})
		_ = cmd.Flags().Set("kind", "squad")

		out := templateRunStdout(t, func() error { return runTemplateList(cmd, nil) })

		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		if len(lines) != 2 {
			t.Fatalf("table has %d lines, want a header and one row:\n%s", len(lines), out)
		}
		if want := []string{"ID", "KIND", "NAME", "MEMBERS", "SKILLS", "SIZE", "APPLIED"}; !reflect.DeepEqual(strings.Fields(lines[0]), want) {
			t.Fatalf("header = %v, want %v", strings.Fields(lines[0]), want)
		}
		if want := []string{templateTestSquadID, "squad", "Delivery", "2", "2", "9.0", "KiB", "3"}; !reflect.DeepEqual(strings.Fields(lines[1]), want) {
			t.Fatalf("row = %q, want %q", strings.Fields(lines[1]), want)
		}
	})

	t.Run("json prints the server response unchanged", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawQuery != "" {
				t.Fatalf("query = %q, want none without --kind", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(stored))
		})
		cmd := newSquadTestCmd("list", map[string]string{"kind": "", "output": "json"})

		out := templateRunStdout(t, func() error { return runTemplateList(cmd, nil) })

		if got, want := templateDecodeJSON(t, out), templateDecodeJSON(t, stored); !reflect.DeepEqual(got, want) {
			t.Fatalf("json = %v, want the server response %v", got, want)
		}
	})

	t.Run("empty library", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			templateWriteJSON(t, w, http.StatusOK, []map[string]any{})
		})
		cmd := newSquadTestCmd("list", map[string]string{"kind": "", "output": "table"})
		stderr := captureStderr(t)

		out := templateRunStdout(t, func() error { return runTemplateList(cmd, nil) })

		if out != "" {
			t.Fatalf("stdout = %q, want none", out)
		}
		if got := stderr.read(); !strings.Contains(got, "No templates found.") {
			t.Fatalf("stderr = %q, want No templates found.", got)
		}
	})

	t.Run("unknown kind is rejected before any request", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			t.Fatalf("an invalid kind must not reach the server: %s %s", r.Method, r.URL.Path)
		})
		cmd := newSquadTestCmd("list", map[string]string{"kind": "", "output": "table"})
		_ = cmd.Flags().Set("kind", "team")

		if err := runTemplateList(cmd, nil); err == nil || !strings.Contains(err.Error(), "--kind") {
			t.Fatalf("err = %v, want a --kind validation error", err)
		}
	})
}

func TestRunTemplateShow(t *testing.T) {
	const detail = `{
	  "id": "` + templateTestSquadID + `",
	  "kind": "squad",
	  "name": "Delivery Squad",
	  "description": "A fixed line-up for review and delivery.",
	  "member_count": 2,
	  "skill_count": 2,
	  "size_bytes": 9183,
	  "applied_count": 3,
	  "preview": {
	    "handoff_mode": "leader",
	    "instructions": "Route each issue to the right member.",
	    "members": [
	      {"handle": "delivery-lead", "role": "Squad Leader", "is_leader": true, "is_human": false, "skill_refs": ["./skills/engineering-playbook"], "secret_fields": ["custom_env"]},
	      {"handle": "approver", "role": "Decision Maker", "is_leader": false, "is_human": true, "skill_refs": [], "secret_fields": []}
	    ],
	    "skills": [
	      {"name": "engineering-playbook", "description": "Scope and test rules.", "source": "bundled"},
	      {"name": "skill-creator", "description": "", "source": "url"}
	    ]
	  }
	}`

	t.Run("table resolves the name and prints the preview", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/templates":
				templateWriteJSON(t, w, http.StatusOK, []map[string]any{templateTestSummary(templateTestSquadID, "squad", "Delivery Squad")})
			case r.Method == http.MethodGet && r.URL.Path == "/api/templates/"+templateTestSquadID:
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(detail))
			default:
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
		})
		cmd := newSquadTestCmd("show", map[string]string{"output": "table"})

		out := templateRunStdout(t, func() error { return runTemplateShow(cmd, []string{"delivery squad"}) })

		for _, want := range []string{
			"ID:            " + templateTestSquadID,
			"Name:          Delivery Squad",
			"Kind:          squad",
			"Handoff mode:  leader",
			"Size:          " + formatBytes(9183),
			"Applied:       3",
			"HANDLE", "ROLE", "LEADER", "HUMAN",
			"NAME", "SOURCE", "DESCRIPTION",
			"engineering-playbook", "bundled", "Scope and test rules.",
			"skill-creator", "url",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("table output lacks %q:\n%s", want, out)
			}
		}
		for want, row := range map[string]string{
			`^delivery-lead\s+Squad Leader\s+yes\s*$`: "the leader flags LEADER",
			`^approver\s+Decision Maker\s+yes$`:       "the human member flags HUMAN",
		} {
			if !regexp.MustCompile("(?m)" + want).MatchString(out) {
				t.Fatalf("table output lacks a row where %s:\n%s", row, out)
			}
		}
	})

	t.Run("json takes an ID without listing", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/templates/"+templateTestSquadID {
				t.Fatalf("request = %s %s, want GET /api/templates/%s", r.Method, r.URL.Path, templateTestSquadID)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(detail))
		})
		cmd := newSquadTestCmd("show", map[string]string{"output": "json"})

		out := templateRunStdout(t, func() error { return runTemplateShow(cmd, []string{templateTestSquadID}) })

		if got, want := templateDecodeJSON(t, out), templateDecodeJSON(t, detail); !reflect.DeepEqual(got, want) {
			t.Fatalf("json = %v, want the server response %v", got, want)
		}
	})
}

func newTemplateSaveTestCmd() *cobra.Command {
	return newSquadTestCmd("save", map[string]string{
		"from-agent": "", "from-squad": "", "name": "", "description": "", "output": "json",
	})
}

func TestRunTemplateSave(t *testing.T) {
	const saved = `{"template":{"id":"` + templateTestSquadID + `","kind":"squad","name":"Delivery Squad","member_count":4,"skill_count":2,"preview":{"handoff_mode":"leader"}},"notices":[{"code":"skill_restricted","message":"Left out the restricted skill daily-report."}]}`

	t.Run("squad source with name and description", func(t *testing.T) {
		var gotBody map[string]any
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/templates" {
				t.Fatalf("request = %s %s, want POST /api/templates", r.Method, r.URL.Path)
			}
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Fatalf("decode request body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(saved))
		})
		cmd := newTemplateSaveTestCmd()
		_ = cmd.Flags().Set("from-squad", templateTestSquadID)
		_ = cmd.Flags().Set("name", "Delivery Squad")
		_ = cmd.Flags().Set("description", "Sprint delivery line-up")

		out := templateRunStdout(t, func() error { return runTemplateSave(cmd, nil) })

		wantBody := map[string]any{"kind": "squad", "source_id": templateTestSquadID, "name": "Delivery Squad", "description": "Sprint delivery line-up"}
		if !reflect.DeepEqual(gotBody, wantBody) {
			t.Fatalf("body = %#v, want %#v", gotBody, wantBody)
		}
		if got, want := templateDecodeJSON(t, out), templateDecodeJSON(t, saved); !reflect.DeepEqual(got, want) {
			t.Fatalf("json = %v, want the server response %v", got, want)
		}
	})

	t.Run("agent source resolved by name prints a table", func(t *testing.T) {
		var gotBody map[string]any
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
				if got := r.URL.Query().Get("workspace_id"); got != "workspace-123" {
					t.Fatalf("workspace_id = %q, want workspace-123", got)
				}
				templateWriteJSON(t, w, http.StatusOK, []map[string]any{
					{"id": "33333333-3333-4333-8333-333333333333", "name": "Release Manager"},
					{"id": templateTestAgentID, "name": "Docs Maintainer"},
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/templates":
				if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
					t.Fatalf("decode request body: %v", err)
				}
				templateWriteJSON(t, w, http.StatusCreated, map[string]any{
					"template": map[string]any{"id": templateTestAgentID, "kind": "agent", "name": "Docs Maintainer", "member_count": 1, "skill_count": 2},
					"notices":  []map[string]any{{"code": "secrets_excluded", "message": "custom_env stays out of the template."}},
				})
			default:
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
		})
		cmd := newTemplateSaveTestCmd()
		_ = cmd.Flags().Set("from-agent", "docs maintainer")
		_ = cmd.Flags().Set("output", "table")

		out := templateRunStdout(t, func() error { return runTemplateSave(cmd, nil) })

		wantBody := map[string]any{"kind": "agent", "source_id": templateTestAgentID}
		if !reflect.DeepEqual(gotBody, wantBody) {
			t.Fatalf("body = %#v, want %#v", gotBody, wantBody)
		}
		for _, want := range []string{
			"Template saved: Docs Maintainer (" + templateTestAgentID + ") (agent, 1 agents, 2 skills)",
			"  custom_env stays out of the template.",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("table output lacks %q:\n%s", want, out)
			}
		}
	})

	t.Run("source flags are exclusive and required", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			t.Fatalf("an invalid source must not reach the server: %s %s", r.Method, r.URL.Path)
		})

		both := newTemplateSaveTestCmd()
		_ = both.Flags().Set("from-agent", "Docs Maintainer")
		_ = both.Flags().Set("from-squad", "Delivery Squad")
		if err := runTemplateSave(both, nil); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("err = %v, want a mutually exclusive error", err)
		}

		none := newTemplateSaveTestCmd()
		if err := runTemplateSave(none, nil); err == nil || !strings.Contains(err.Error(), "one of --from-agent or --from-squad is required") {
			t.Fatalf("err = %v, want a missing source error", err)
		}
	})
}

func TestRunTemplateImport(t *testing.T) {
	packagePath := filepath.Join(t.TempDir(), "release-squad.squad")
	packageBytes := []byte("PK\x03\x04package-bytes")
	if err := os.WriteFile(packagePath, packageBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	const imported = `{"template":{"id":"` + templateTestSquadID + `","kind":"squad","name":"Release Squad","source_type":"file","source_id":null,"member_count":4,"skill_count":2},"notices":[]}`

	t.Run("uploads the package with its name", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/templates/import" {
				t.Fatalf("request = %s %s, want POST /api/templates/import", r.Method, r.URL.Path)
			}
			if got := r.Header.Get("X-Workspace-ID"); got != "workspace-123" {
				t.Fatalf("X-Workspace-ID = %q, want workspace-123", got)
			}
			if err := r.ParseMultipartForm(16 << 20); err != nil {
				t.Fatalf("parse multipart: %v", err)
			}
			if got := r.FormValue("name"); got != "Release Line-up" {
				t.Fatalf("name field = %q, want Release Line-up", got)
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Fatalf("file field: %v", err)
			}
			defer file.Close()
			if got := header.Filename; got != "release-squad.squad" {
				t.Fatalf("filename = %q, want release-squad.squad", got)
			}
			got, err := io.ReadAll(file)
			if err != nil {
				t.Fatalf("read upload: %v", err)
			}
			if !bytes.Equal(got, packageBytes) {
				t.Fatalf("uploaded bytes = %q, want the file content", got)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(imported))
		})
		cmd := newSquadTestCmd("import", map[string]string{"file": "", "name": "", "output": "json"})
		_ = cmd.Flags().Set("file", packagePath)
		_ = cmd.Flags().Set("name", "Release Line-up")

		out := templateRunStdout(t, func() error { return runTemplateImport(cmd, nil) })

		if got, want := templateDecodeJSON(t, out), templateDecodeJSON(t, imported); !reflect.DeepEqual(got, want) {
			t.Fatalf("json = %v, want the server response %v", got, want)
		}
	})

	t.Run("leaves the name to the package", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseMultipartForm(16 << 20); err != nil {
				t.Fatalf("parse multipart: %v", err)
			}
			if _, ok := r.MultipartForm.Value["name"]; ok {
				t.Fatalf("name field sent without --name: %v", r.MultipartForm.Value)
			}
			templateWriteJSON(t, w, http.StatusCreated, map[string]any{
				"template": map[string]any{"id": templateTestSquadID, "kind": "squad", "name": "Release Squad", "member_count": 4, "skill_count": 2},
				"notices":  []map[string]any{},
			})
		})
		cmd := newSquadTestCmd("import", map[string]string{"file": "", "name": "", "output": "table"})
		_ = cmd.Flags().Set("file", packagePath)

		out := templateRunStdout(t, func() error { return runTemplateImport(cmd, nil) })

		if want := "Template imported: Release Squad (" + templateTestSquadID + ") (squad, 4 agents, 2 skills)"; !strings.Contains(out, want) {
			t.Fatalf("table output lacks %q:\n%s", want, out)
		}
	})

	t.Run("requires a readable file", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			t.Fatalf("an invalid --file must not reach the server: %s %s", r.Method, r.URL.Path)
		})

		missing := newSquadTestCmd("import", map[string]string{"file": "", "name": "", "output": "json"})
		if err := runTemplateImport(missing, nil); err == nil || !strings.Contains(err.Error(), "--file is required") {
			t.Fatalf("err = %v, want a --file is required error", err)
		}

		unreadable := newSquadTestCmd("import", map[string]string{"file": "", "name": "", "output": "json"})
		_ = unreadable.Flags().Set("file", filepath.Join(t.TempDir(), "missing.squad"))
		if err := runTemplateImport(unreadable, nil); err == nil || !strings.Contains(err.Error(), "read template package") {
			t.Fatalf("err = %v, want a read error naming the package", err)
		}
	})
}

func TestRunTemplateExport(t *testing.T) {
	zipBytes := []byte("PK\x05\x06package-bytes")

	t.Run("default file name comes from the template name", func(t *testing.T) {
		t.Chdir(t.TempDir())
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/templates":
				templateWriteJSON(t, w, http.StatusOK, []map[string]any{templateTestSummary(templateTestSquadID, "squad", "Delivery Squad")})
			case r.Method == http.MethodGet && r.URL.Path == "/api/templates/"+templateTestSquadID+"/export":
				w.Header().Set("Content-Type", "application/zip")
				_, _ = w.Write(zipBytes)
			default:
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
		})
		cmd := newSquadTestCmd("export", map[string]string{"out": "", "output": "json"})
		stderr := captureStderr(t)

		out := templateRunStdout(t, func() error { return runTemplateExport(cmd, []string{"Delivery Squad"}) })

		notice := stderr.read()
		written, err := os.ReadFile("Delivery Squad.squad")
		if err != nil {
			t.Fatalf("expected ./Delivery Squad.squad: %v", err)
		}
		if !bytes.Equal(written, zipBytes) {
			t.Fatalf("written bytes = %q, want the exported package", written)
		}
		want := map[string]any{"id": templateTestSquadID, "file": "Delivery Squad.squad", "bytes": float64(len(zipBytes))}
		if got := templateDecodeJSON(t, out); !reflect.DeepEqual(got, want) {
			t.Fatalf("json = %v, want %v", got, want)
		}
		for _, want := range []string{"excluded automatically", "review before sharing"} {
			if !strings.Contains(notice, want) {
				t.Fatalf("stderr = %q, want it to mention %q", notice, want)
			}
		}
		if strings.Contains(notice, "--exclude") {
			t.Fatalf("stderr = %q, template export has no --exclude flags", notice)
		}
	})

	t.Run("an ID argument reads the name from the template detail", func(t *testing.T) {
		t.Chdir(t.TempDir())
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/templates/"+templateTestSquadID:
				templateWriteJSON(t, w, http.StatusOK, templateTestSummary(templateTestSquadID, "squad", "Delivery Squad"))
			case r.Method == http.MethodGet && r.URL.Path == "/api/templates/"+templateTestSquadID+"/export":
				_, _ = w.Write(zipBytes)
			default:
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
		})
		cmd := newSquadTestCmd("export", map[string]string{"out": "", "output": "table"})
		stderr := captureStderr(t)

		out := templateRunStdout(t, func() error { return runTemplateExport(cmd, []string{templateTestSquadID}) })

		stderr.read()
		if _, err := os.Stat("Delivery Squad.squad"); err != nil {
			t.Fatalf("expected ./Delivery Squad.squad: %v", err)
		}
		if want := "Template exported: Delivery Squad.squad (" + strconv.Itoa(len(zipBytes)) + " bytes)"; !strings.Contains(out, want) {
			t.Fatalf("stdout = %q, want %q", out, want)
		}
	})

	t.Run("--out creates parent directories without reading the name", func(t *testing.T) {
		t.Chdir(t.TempDir())
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/templates/"+templateTestSquadID+"/export" {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			_, _ = w.Write(zipBytes)
		})
		outFile := filepath.Join(t.TempDir(), "nested", "dir", "custom.squad")
		cmd := newSquadTestCmd("export", map[string]string{"out": "", "output": "json"})
		_ = cmd.Flags().Set("out", outFile)
		stderr := captureStderr(t)

		out := templateRunStdout(t, func() error { return runTemplateExport(cmd, []string{templateTestSquadID}) })

		stderr.read()
		written, err := os.ReadFile(outFile)
		if err != nil {
			t.Fatalf("expected %s: %v", outFile, err)
		}
		if !bytes.Equal(written, zipBytes) {
			t.Fatalf("written bytes = %q, want the exported package", written)
		}
		if got := templateDecodeJSON(t, out); !reflect.DeepEqual(got, map[string]any{"id": templateTestSquadID, "file": outFile, "bytes": float64(len(zipBytes))}) {
			t.Fatalf("json = %v", got)
		}
	})

	t.Run("default file name replaces characters a file name cannot hold", func(t *testing.T) {
		cases := []struct {
			label    string
			name     string
			wantFile string
		}{
			{"path separators", `Review/QA\Team`, "Review-QA-Team.squad"},
			{"control character", "line\x01break", "line-break.squad"},
			{"reserved characters", `a<b>c:d"e|f?g*h`, "a-b-c-d-e-f-g-h.squad"},
			{"only replaced characters", `<>:"|?*/\`, "---------.squad"},
			{"empty name", "", "template.squad"},
		}
		for _, tc := range cases {
			t.Run(tc.label, func(t *testing.T) {
				t.Chdir(t.TempDir())
				squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
					switch {
					case r.Method == http.MethodGet && r.URL.Path == "/api/templates/"+templateTestSquadID:
						templateWriteJSON(t, w, http.StatusOK, templateTestSummary(templateTestSquadID, "squad", tc.name))
					case r.Method == http.MethodGet && r.URL.Path == "/api/templates/"+templateTestSquadID+"/export":
						_, _ = w.Write(zipBytes)
					default:
						t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
					}
				})
				cmd := newSquadTestCmd("export", map[string]string{"out": "", "output": "table"})
				stderr := captureStderr(t)

				templateRunStdout(t, func() error { return runTemplateExport(cmd, []string{templateTestSquadID}) })

				stderr.read()
				entries, err := os.ReadDir(".")
				if err != nil {
					t.Fatalf("read the working directory: %v", err)
				}
				if len(entries) != 1 || entries[0].Name() != tc.wantFile {
					names := make([]string, 0, len(entries))
					for _, entry := range entries {
						names = append(names, entry.Name())
					}
					t.Fatalf("files in the working directory = %v, want only %s", names, tc.wantFile)
				}
				written, err := os.ReadFile(tc.wantFile)
				if err != nil {
					t.Fatalf("expected ./%s: %v", tc.wantFile, err)
				}
				if !bytes.Equal(written, zipBytes) {
					t.Fatalf("written bytes = %q, want the exported package", written)
				}
			})
		}
	})
}

func newTemplateApplyTestCmd() *cobra.Command {
	return newSquadTestCmd("apply", map[string]string{
		"runtime-id": "", "model": "", "name": "",
		"skill-conflict": "reuse", "agent-name-conflict": "rename", "output": "json",
	})
}

func TestRunTemplateApply(t *testing.T) {
	const applied = `{"kind":"squad","squad":{"id":"0193bc45-1a2b-7c3d-9e0f-415263748596","name":"Delivery Squad"},"agents":[{"handle":"delivery-lead","id":"0193cd56-2b3c-7d4e-8f9a-5263748596a7","name":"Delivery Lead"},{"handle":"delivery-engineer","id":"0193de67-3c4d-7e5f-8a9b-63748596a7b8","name":"Delivery Engineer-2"}],"skills":[{"name":"engineering-playbook","status":"created"},{"name":"skill-creator","status":"reused"}],"notices":[{"code":"skill_reused","message":"Reused the existing skill skill-creator."}]}`

	t.Run("sends the required runtime and both defaults", func(t *testing.T) {
		var gotBody map[string]any
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/templates/"+templateTestSquadID+"/apply" {
				t.Fatalf("request = %s %s, want POST /api/templates/%s/apply", r.Method, r.URL.Path, templateTestSquadID)
			}
			if got := r.Header.Get("X-Workspace-ID"); got != "workspace-123" {
				t.Fatalf("X-Workspace-ID = %q, want workspace-123", got)
			}
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Fatalf("decode request body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(applied))
		})
		cmd := newTemplateApplyTestCmd()
		_ = cmd.Flags().Set("runtime-id", templateTestRuntimeID)

		out := templateRunStdout(t, func() error { return runTemplateApply(cmd, []string{templateTestSquadID}) })

		wantBody := map[string]any{"runtime_id": templateTestRuntimeID, "skill_conflict": "reuse", "agent_name_conflict": "rename"}
		if !reflect.DeepEqual(gotBody, wantBody) {
			t.Fatalf("body = %#v, want %#v", gotBody, wantBody)
		}
		if got, want := templateDecodeJSON(t, out), templateDecodeJSON(t, applied); !reflect.DeepEqual(got, want) {
			t.Fatalf("json = %v, want the server response %v", got, want)
		}
	})

	t.Run("sends the flags that were set", func(t *testing.T) {
		var gotBody map[string]any
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Fatalf("decode request body: %v", err)
			}
			templateWriteJSON(t, w, http.StatusCreated, map[string]any{
				"kind":   "agent",
				"agents": []map[string]any{{"handle": "docs-maintainer", "id": templateTestAgentID, "name": "Docs Maintainer"}},
				"skills": []map[string]any{},
			})
		})
		cmd := newTemplateApplyTestCmd()
		_ = cmd.Flags().Set("runtime-id", templateTestRuntimeID)
		_ = cmd.Flags().Set("model", "")
		_ = cmd.Flags().Set("name", "Squad Docs")
		_ = cmd.Flags().Set("skill-conflict", "fail")
		_ = cmd.Flags().Set("agent-name-conflict", "fail")

		templateRunStdout(t, func() error { return runTemplateApply(cmd, []string{templateTestSquadID}) })

		wantBody := map[string]any{
			"runtime_id": templateTestRuntimeID, "skill_conflict": "fail", "agent_name_conflict": "fail",
			"model": "", "name": "Squad Docs",
		}
		if !reflect.DeepEqual(gotBody, wantBody) {
			t.Fatalf("body = %#v, want %#v", gotBody, wantBody)
		}
	})

	t.Run("table prints what was created", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(applied))
		})
		cmd := newTemplateApplyTestCmd()
		_ = cmd.Flags().Set("runtime-id", templateTestRuntimeID)
		_ = cmd.Flags().Set("output", "table")

		out := templateRunStdout(t, func() error { return runTemplateApply(cmd, []string{templateTestSquadID}) })

		for _, want := range []string{
			"Squad: Delivery Squad (0193bc45-1a2b-7c3d-9e0f-415263748596)",
			"HANDLE", "NAME", "ID",
			"delivery-lead", "Delivery Lead", "0193cd56-2b3c-7d4e-8f9a-5263748596a7",
			"delivery-engineer", "Delivery Engineer-2",
			"SKILL", "STATUS", "engineering-playbook", "created", "skill-creator", "reused",
			"  Reused the existing skill skill-creator.",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("table output lacks %q:\n%s", want, out)
			}
		}
	})

	t.Run("invalid flags are rejected before any request", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			t.Fatalf("an invalid flag must not reach the server: %s %s", r.Method, r.URL.Path)
		})

		missingRuntime := newTemplateApplyTestCmd()
		if err := runTemplateApply(missingRuntime, []string{templateTestSquadID}); err == nil || !strings.Contains(err.Error(), "--runtime-id is required") {
			t.Fatalf("err = %v, want a --runtime-id is required error", err)
		}

		badSkillConflict := newTemplateApplyTestCmd()
		_ = badSkillConflict.Flags().Set("runtime-id", templateTestRuntimeID)
		_ = badSkillConflict.Flags().Set("skill-conflict", "overwrite")
		if err := runTemplateApply(badSkillConflict, []string{templateTestSquadID}); err == nil || !strings.Contains(err.Error(), "--skill-conflict") {
			t.Fatalf("err = %v, want a --skill-conflict validation error", err)
		}

		badNameConflict := newTemplateApplyTestCmd()
		_ = badNameConflict.Flags().Set("runtime-id", templateTestRuntimeID)
		_ = badNameConflict.Flags().Set("agent-name-conflict", "skip")
		if err := runTemplateApply(badNameConflict, []string{templateTestSquadID}); err == nil || !strings.Contains(err.Error(), "--agent-name-conflict") {
			t.Fatalf("err = %v, want a --agent-name-conflict validation error", err)
		}
	})
}

func TestRunTemplateDelete(t *testing.T) {
	t.Run("table", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete || r.URL.Path != "/api/templates/"+templateTestSquadID {
				t.Fatalf("request = %s %s, want DELETE /api/templates/%s", r.Method, r.URL.Path, templateTestSquadID)
			}
			if got := r.Header.Get("X-Workspace-ID"); got != "workspace-123" {
				t.Fatalf("X-Workspace-ID = %q, want workspace-123", got)
			}
			w.WriteHeader(http.StatusNoContent)
		})
		cmd := newSquadTestCmd("delete", map[string]string{"output": "table"})
		stderr := captureStderr(t)

		out := templateRunStdout(t, func() error { return runTemplateDelete(cmd, []string{templateTestSquadID}) })

		if out != "" {
			t.Fatalf("stdout = %q, want none", out)
		}
		if got := stderr.read(); !strings.Contains(got, "Template "+templateTestSquadID+" deleted.") {
			t.Fatalf("stderr = %q, want the deletion echo", got)
		}
	})

	t.Run("json with a name argument", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/templates":
				templateWriteJSON(t, w, http.StatusOK, []map[string]any{templateTestSummary(templateTestSquadID, "squad", "Delivery Squad")})
			case r.Method == http.MethodDelete && r.URL.Path == "/api/templates/"+templateTestSquadID:
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
		})
		cmd := newSquadTestCmd("delete", map[string]string{"output": "json"})

		out := templateRunStdout(t, func() error { return runTemplateDelete(cmd, []string{"Delivery Squad"}) })

		if got := templateDecodeJSON(t, out); !reflect.DeepEqual(got, map[string]any{"id": templateTestSquadID, "deleted": true}) {
			t.Fatalf("json = %v", got)
		}
	})

	t.Run("a server refusal is reported", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"insufficient permissions"}`))
		})
		cmd := newSquadTestCmd("delete", map[string]string{"output": "table"})

		_, err := captureStdout(t, func() error { return runTemplateDelete(cmd, []string{templateTestSquadID}) })

		var httpErr *cli.HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusForbidden {
			t.Fatalf("err = %v, want a 403 HTTPError", err)
		}
		if got := cli.FormatError(err, false); !strings.Contains(got, "insufficient permissions") {
			t.Fatalf("message = %q, want the server's sentence", got)
		}
	})
}

func TestTemplateCommandsShowForbiddenReason(t *testing.T) {
	const sentence = `The template member "delivery-lead" cannot use the runtime because it belongs to another workspace.`
	packagePath := filepath.Join(t.TempDir(), "package.squad")
	if err := os.WriteFile(packagePath, []byte("PK\x05\x06package-bytes"), 0o644); err != nil {
		t.Fatalf("write package: %v", err)
	}

	cases := []struct {
		name string
		run  func(t *testing.T) error
	}{
		{"save", func(t *testing.T) error {
			cmd := newTemplateSaveTestCmd()
			_ = cmd.Flags().Set("from-squad", templateTestSquadID)
			_, err := captureStdout(t, func() error { return runTemplateSave(cmd, nil) })
			return err
		}},
		{"import", func(t *testing.T) error {
			cmd := newSquadTestCmd("import", map[string]string{"file": "", "name": "", "output": "json"})
			_ = cmd.Flags().Set("file", packagePath)
			_, err := captureStdout(t, func() error { return runTemplateImport(cmd, nil) })
			return err
		}},
		{"apply", func(t *testing.T) error {
			cmd := newTemplateApplyTestCmd()
			_ = cmd.Flags().Set("runtime-id", templateTestRuntimeID)
			_, err := captureStdout(t, func() error { return runTemplateApply(cmd, []string{templateTestSquadID}) })
			return err
		}},
		{"delete", func(t *testing.T) error {
			cmd := newSquadTestCmd("delete", map[string]string{"output": "json"})
			_, err := captureStdout(t, func() error { return runTemplateDelete(cmd, []string{templateTestSquadID}) })
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":  sentence,
					"code":   "runtime_not_usable",
					"params": map[string]any{"handle": "delivery-lead"},
				})
			})

			err := tc.run(t)
			if err == nil {
				t.Fatalf("err = nil, want the server's 403")
			}
			if got := cli.FormatError(err, false); !strings.Contains(got, sentence) {
				t.Fatalf("message = %q, want it to contain the server's sentence %q", got, sentence)
			}
			if got := cli.ExitCodeFor(err); got != cli.ExitAuth {
				t.Fatalf("exit code = %d, want %d, the code for a 403", got, cli.ExitAuth)
			}
		})
	}

	t.Run("a 403 without a sentence keeps the CLI's own message", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		})
		cmd := newTemplateApplyTestCmd()
		_ = cmd.Flags().Set("runtime-id", templateTestRuntimeID)

		_, err := captureStdout(t, func() error { return runTemplateApply(cmd, []string{templateTestSquadID}) })

		var userMsg *cli.UserMessageError
		if errors.As(err, &userMsg) {
			t.Fatalf("err = %v, want the CLI's own message for a 403 without a sentence", err)
		}
		var httpErr *cli.HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusForbidden {
			t.Fatalf("err = %v, want a 403 HTTPError", err)
		}
	})
}

func TestResolveTemplate(t *testing.T) {
	t.Run("a UUID passes through without a request", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			t.Fatalf("a UUID must not trigger a request: %s %s", r.Method, r.URL.Path)
		})
		client, err := newAPIClient(newSquadTestCmd("show", nil))
		if err != nil {
			t.Fatalf("newAPIClient: %v", err)
		}

		id, name, err := resolveTemplate(context.Background(), client, templateTestSquadID)
		if err != nil || id != templateTestSquadID || name != "" {
			t.Fatalf("resolveTemplate = %q, %q, %v; want the UUID and no name", id, name, err)
		}
	})

	t.Run("a name matches exactly and case-insensitively", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/templates" {
				t.Fatalf("request = %s %s, want GET /api/templates", r.Method, r.URL.Path)
			}
			templateWriteJSON(t, w, http.StatusOK, []map[string]any{
				templateTestSummary(templateTestAgentID, "agent", "Delivery Squad Planner"),
				templateTestSummary(templateTestSquadID, "squad", "Delivery Squad"),
			})
		})
		client, err := newAPIClient(newSquadTestCmd("show", nil))
		if err != nil {
			t.Fatalf("newAPIClient: %v", err)
		}

		id, name, err := resolveTemplate(context.Background(), client, " delivery SQUAD ")
		if err != nil || id != templateTestSquadID || name != "Delivery Squad" {
			t.Fatalf("resolveTemplate = %q, %q, %v; want the squad template", id, name, err)
		}
	})

	t.Run("an unknown name is reported", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			templateWriteJSON(t, w, http.StatusOK, []map[string]any{templateTestSummary(templateTestSquadID, "squad", "Delivery Squad")})
		})
		client, err := newAPIClient(newSquadTestCmd("show", nil))
		if err != nil {
			t.Fatalf("newAPIClient: %v", err)
		}

		if _, _, err := resolveTemplate(context.Background(), client, "Delivery"); err == nil || !strings.Contains(err.Error(), `no template named "Delivery"`) {
			t.Fatalf("err = %v, want no template named %q", err, "Delivery")
		}
	})

	t.Run("a duplicated name lists every candidate", func(t *testing.T) {
		squadTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			templateWriteJSON(t, w, http.StatusOK, []map[string]any{
				templateTestSummary(templateTestAgentID, "agent", "Review"),
				templateTestSummary(templateTestSquadID, "squad", "Review"),
			})
		})
		client, err := newAPIClient(newSquadTestCmd("show", nil))
		if err != nil {
			t.Fatalf("newAPIClient: %v", err)
		}

		_, _, err = resolveTemplate(context.Background(), client, "review")
		if err == nil {
			t.Fatal("expected an ambiguous-name error")
		}
		for _, want := range []string{`multiple templates named "review"`, templateTestAgentID + "  Review (agent)", templateTestSquadID + "  Review (squad)"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want it to contain %q", err, want)
			}
		}
	})
}
