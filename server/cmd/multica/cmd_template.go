package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var templateCmd = &cobra.Command{
	Use:   "template",
	Short: "Work with agent and squad templates",
}

var templateListCmd = &cobra.Command{
	Use:   "list",
	Short: "List templates in the workspace",
	Args:  cobra.NoArgs,
	RunE:  runTemplateList,
}

func runTemplateList(cmd *cobra.Command, _ []string) error {
	kind, _ := cmd.Flags().GetString("kind")
	if kind != "" && kind != "agent" && kind != "squad" {
		return fmt.Errorf("--kind must be 'agent' or 'squad'")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	path := "/api/templates"
	if kind != "" {
		path += "?" + url.Values{"kind": {kind}}.Encode()
	}
	var templates []map[string]any
	if err := client.GetJSON(ctx, path, &templates); err != nil {
		return fmt.Errorf("list templates: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, templates)
	}

	if len(templates) == 0 {
		fmt.Fprintln(os.Stderr, "No templates found.")
		return nil
	}

	rows := make([][]string, 0, len(templates))
	for _, t := range templates {
		rows = append(rows, []string{
			strVal(t, "id"), strVal(t, "kind"), strVal(t, "name"),
			strVal(t, "member_count"), strVal(t, "skill_count"),
			templateSizeCell(t), strVal(t, "applied_count"),
		})
	}
	cli.PrintTable(os.Stdout, []string{"ID", "KIND", "NAME", "MEMBERS", "SKILLS", "SIZE", "APPLIED"}, rows)
	return nil
}

func templateSizeCell(t map[string]any) string {
	size, ok := t["size_bytes"].(float64)
	if !ok {
		return strVal(t, "size_bytes")
	}
	return formatBytes(int64(size))
}

var templateShowCmd = &cobra.Command{
	Use:   "show <template>",
	Short: "Show a template's details and content preview",
	Args:  exactArgs(1),
	RunE:  runTemplateShow,
}

func runTemplateShow(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	templateID, _, err := resolveTemplate(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve template: %w", err)
	}

	var template map[string]any
	if err := client.GetJSON(ctx, "/api/templates/"+templateID, &template); err != nil {
		return fmt.Errorf("get template: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, template)
	}

	preview := templateObject(template, "preview")
	fmt.Printf("%-15s%s\n", "ID:", strVal(template, "id"))
	fmt.Printf("%-15s%s\n", "Name:", strVal(template, "name"))
	fmt.Printf("%-15s%s\n", "Kind:", strVal(template, "kind"))
	fmt.Printf("%-15s%s\n", "Description:", strVal(template, "description"))
	fmt.Printf("%-15s%s\n", "Handoff mode:", strVal(preview, "handoff_mode"))
	fmt.Printf("%-15s%s\n", "Members:", strVal(template, "member_count"))
	fmt.Printf("%-15s%s\n", "Skills:", strVal(template, "skill_count"))
	fmt.Printf("%-15s%s\n", "Size:", templateSizeCell(template))
	fmt.Printf("%-15s%s\n", "Applied:", strVal(template, "applied_count"))

	memberRows := make([][]string, 0)
	for _, member := range templateObjects(preview, "members") {
		memberRows = append(memberRows, []string{
			strVal(member, "handle"), strVal(member, "role"),
			templateYesCell(member, "is_leader"), templateYesCell(member, "is_human"),
		})
	}
	cli.PrintTable(os.Stdout, []string{"HANDLE", "ROLE", "LEADER", "HUMAN"}, memberRows)

	skillRows := make([][]string, 0)
	for _, skill := range templateObjects(preview, "skills") {
		skillRows = append(skillRows, []string{
			strVal(skill, "name"), strVal(skill, "source"), strVal(skill, "description"),
		})
	}
	cli.PrintTable(os.Stdout, []string{"NAME", "SOURCE", "DESCRIPTION"}, skillRows)
	return nil
}

func templateYesCell(m map[string]any, key string) string {
	if flag, _ := m[key].(bool); flag {
		return "yes"
	}
	return ""
}

var templateSaveCmd = &cobra.Command{
	Use:   "save",
	Short: "Save an existing agent or squad as a template",
	Long: `Save an existing agent or squad as a reusable template in the workspace
library.

Pass exactly one of --from-agent or --from-squad (name or ID). --name and
--description override the defaults; the name defaults to the source's name.

The template stores a portable .squad package: names, descriptions,
instructions, conversation starters, emoji avatars, member roles, the handoff
mode, and the source's skills with their files. Secret and machine-local
fields never enter a template (custom_env, mcp_config, custom_args,
runtime_config, OAuth connections); runtime bindings are chosen at apply
time instead. Squad sources follow the squad export member rules: members
you cannot access and restricted skills are left out and reported in the
response notices, while the leader is always included.`,
	Args: cobra.NoArgs,
	RunE: runTemplateSave,
}

func runTemplateSave(cmd *cobra.Command, _ []string) error {
	fromAgent, _ := cmd.Flags().GetString("from-agent")
	fromSquad, _ := cmd.Flags().GetString("from-squad")
	switch {
	case fromAgent != "" && fromSquad != "":
		return fmt.Errorf("--from-agent and --from-squad are mutually exclusive")
	case fromAgent == "" && fromSquad == "":
		return fmt.Errorf("one of --from-agent or --from-squad is required")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	body := map[string]any{}
	if fromAgent != "" {
		agentID, err := resolveAgent(ctx, client, fromAgent)
		if err != nil {
			return fmt.Errorf("resolve agent: %w", err)
		}
		body["kind"] = "agent"
		body["source_id"] = agentID
	} else {
		squadID, err := resolveSquad(ctx, client, fromSquad)
		if err != nil {
			return fmt.Errorf("resolve squad: %w", err)
		}
		body["kind"] = "squad"
		body["source_id"] = squadID
	}
	if v, _ := cmd.Flags().GetString("name"); v != "" {
		body["name"] = v
	}
	if v, _ := cmd.Flags().GetString("description"); v != "" {
		body["description"] = v
	}

	var result map[string]any
	if err := client.PostJSON(ctx, "/api/templates", body, &result); err != nil {
		return templateRequestError("save template", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	printTemplateStored("Template saved", result)
	return nil
}

var templateImportCmd = &cobra.Command{
	Use:   "import",
	Short: "Import a .squad package file as a template",
	Long: `Import a .squad package (the SQUAD.md directory convention packed as a
standard ZIP) as a workspace template.

--name overrides the template name; it defaults to the package's SQUAD.md
name. The kind is inferred from the content: a package with exactly one
agent member and no human members becomes an agent template, every other
package becomes a squad template.

Import only registers the template. Agents, skills, and squads are created
when the template is applied, never at import time.`,
	Args: cobra.NoArgs,
	RunE: runTemplateImport,
}

func runTemplateImport(cmd *cobra.Command, _ []string) error {
	filePath, _ := cmd.Flags().GetString("file")
	if filePath == "" {
		return fmt.Errorf("--file is required")
	}
	fileData, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("read template package: %w", err)
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cli.AtLeastAPITimeout(60*time.Second))
	defer cancel()

	name, _ := cmd.Flags().GetString("name")
	var result map[string]any
	if err := client.ImportTemplateFile(ctx, fileData, filepath.Base(filePath), name, &result); err != nil {
		return templateRequestError("import template", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	printTemplateStored("Template imported", result)
	return nil
}

var templateExportCmd = &cobra.Command{
	Use:   "export <template>",
	Short: "Export a template as a .squad package file",
	Long: `Export a template's stored .squad package to disk.

By default writes <name>.squad into the current directory; pass --out to
choose the path (parent directories are created). The bytes are the package
exactly as it was saved or imported, so export, delete, and re-import
round-trip unchanged.

Prompts, bundled skill files, and external skill URLs travel as written —
review them before sharing the file outside the workspace.`,
	Args: exactArgs(1),
	RunE: runTemplateExport,
}

const templateExportReviewNotice = "Note: Env vars, MCP configs, runtimes, and member emails are excluded automatically. Prompts, bundled skill files, and external skill URLs are exported as written — review before sharing.\n"

func runTemplateExport(cmd *cobra.Command, args []string) error {
	outPath, _ := cmd.Flags().GetString("out")

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cli.AtLeastAPITimeout(60*time.Second))
	defer cancel()

	templateID, templateName, err := resolveTemplate(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve template: %w", err)
	}
	if outPath == "" {
		if templateName == "" {
			var template map[string]any
			if err := client.GetJSON(ctx, "/api/templates/"+templateID, &template); err != nil {
				return fmt.Errorf("get template: %w", err)
			}
			templateName = strVal(template, "name")
		}
		var fileName strings.Builder
		for _, r := range templateName {
			if strings.ContainsRune(`/\<>:"|?*`, r) || unicode.IsControl(r) {
				fileName.WriteByte('-')
				continue
			}
			fileName.WriteRune(r)
		}
		outPath = "template.squad"
		if fileName.Len() > 0 {
			outPath = fileName.String() + ".squad"
		}
	}

	zipBytes, err := client.DownloadFile(ctx, "/api/templates/"+templateID+"/export")
	if err != nil {
		return fmt.Errorf("export template: %w", err)
	}
	if parent := filepath.Dir(outPath); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return fmt.Errorf("create output directory: %w", err)
		}
	}
	if err := os.WriteFile(outPath, zipBytes, 0o644); err != nil {
		return fmt.Errorf("write template package: %w", err)
	}

	fmt.Fprint(os.Stderr, templateExportReviewNotice)
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, map[string]any{
			"id":    templateID,
			"file":  outPath,
			"bytes": len(zipBytes),
		})
	}
	fmt.Printf("Template exported: %s (%d bytes)\n", outPath, len(zipBytes))
	return nil
}

var templateApplyCmd = &cobra.Command{
	Use:   "apply <template>",
	Short: "Apply a template, creating its agents and squad in one step",
	Long: `Apply a template in one server-side transaction: bundled skills, every
agent member, and — for a squad template — the squad with its leader, member
roles, and handoff mode are created together, or nothing is.

--runtime-id is required: every created agent binds to it (a template never
carries a runtime). --model optionally picks a model on that runtime; the
runtime's own default applies when omitted. --name overrides the new squad's
or agent's name, which defaults to the template's name.

Skills: an existing workspace skill with the same name is reused by default;
--skill-conflict rename creates a suffixed copy instead, fail stops.
Agent names: a conflicting name gets a numeric suffix by default;
--agent-name-conflict fail stops instead.

The JSON output carries the new squad id and every new agent id so scripts
can continue from them.`,
	Args: exactArgs(1),
	RunE: runTemplateApply,
}

func runTemplateApply(cmd *cobra.Command, args []string) error {
	runtimeID, _ := cmd.Flags().GetString("runtime-id")
	if runtimeID == "" {
		return fmt.Errorf("--runtime-id is required")
	}
	skillConflict, _ := cmd.Flags().GetString("skill-conflict")
	if skillConflict != "reuse" && skillConflict != "rename" && skillConflict != "fail" {
		return fmt.Errorf("--skill-conflict must be one of: reuse, rename, or fail")
	}
	agentNameConflict, _ := cmd.Flags().GetString("agent-name-conflict")
	if agentNameConflict != "rename" && agentNameConflict != "fail" {
		return fmt.Errorf("--agent-name-conflict must be one of: rename or fail")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cli.AtLeastAPITimeout(5*time.Minute))
	defer cancel()

	templateID, _, err := resolveTemplate(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve template: %w", err)
	}

	body := map[string]any{
		"runtime_id":          runtimeID,
		"skill_conflict":      skillConflict,
		"agent_name_conflict": agentNameConflict,
	}
	if cmd.Flags().Changed("model") {
		v, _ := cmd.Flags().GetString("model")
		body["model"] = v
	}
	if cmd.Flags().Changed("name") {
		v, _ := cmd.Flags().GetString("name")
		body["name"] = v
	}

	var result map[string]any
	if err := client.PostJSON(ctx, "/api/templates/"+templateID+"/apply", body, &result); err != nil {
		return templateRequestError("apply template", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}

	if squad := templateObject(result, "squad"); squad != nil {
		fmt.Printf("Squad: %s (%s)\n", strVal(squad, "name"), strVal(squad, "id"))
	}
	agentRows := make([][]string, 0)
	for _, agent := range templateObjects(result, "agents") {
		agentRows = append(agentRows, []string{strVal(agent, "handle"), strVal(agent, "name"), strVal(agent, "id")})
	}
	cli.PrintTable(os.Stdout, []string{"HANDLE", "NAME", "ID"}, agentRows)
	skillRows := make([][]string, 0)
	for _, skill := range templateObjects(result, "skills") {
		skillRows = append(skillRows, []string{strVal(skill, "name"), strVal(skill, "status")})
	}
	cli.PrintTable(os.Stdout, []string{"SKILL", "STATUS"}, skillRows)
	printTemplateNotices(result)
	return nil
}

var templateDeleteCmd = &cobra.Command{
	Use:   "delete <template>",
	Short: "Delete a template",
	Long: `Delete a template from the workspace library.

Deleting a template leaves every agent, skill, and squad created from it
untouched. Only the template's creator or a workspace owner/admin may delete
it; the server rejects other members with 403.`,
	Args: exactArgs(1),
	RunE: runTemplateDelete,
}

func runTemplateDelete(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	templateID, _, err := resolveTemplate(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve template: %w", err)
	}
	if err := client.DeleteJSON(ctx, "/api/templates/"+templateID); err != nil {
		return templateRequestError("delete template", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, map[string]any{"id": templateID, "deleted": true})
	}
	fmt.Fprintf(os.Stderr, "Template %s deleted.\n", templateID)
	return nil
}

// resolveTemplate passes a UUID through and otherwise matches a template by
// its exact name, case-insensitively. Template names are not unique, so more
// than one match is an error that lists every candidate. The second result is
// the matched template's name, empty for a UUID.
func resolveTemplate(ctx context.Context, client *cli.APIClient, nameOrID string) (string, string, error) {
	if uuidRegexp.MatchString(nameOrID) {
		return nameOrID, "", nil
	}
	if client.WorkspaceID == "" {
		return "", "", fmt.Errorf("workspace ID is required to resolve templates; use --workspace-id or set MULTICA_WORKSPACE_ID")
	}

	var templates []map[string]any
	if err := client.GetJSON(ctx, "/api/templates", &templates); err != nil {
		return "", "", fmt.Errorf("fetch templates: %w", err)
	}

	name := strings.TrimSpace(nameOrID)
	var matches []map[string]any
	for _, t := range templates {
		if strings.EqualFold(strVal(t, "name"), name) {
			matches = append(matches, t)
		}
	}
	switch len(matches) {
	case 1:
		return strVal(matches[0], "id"), strVal(matches[0], "name"), nil
	case 0:
		return "", "", fmt.Errorf("no template named %q", name)
	}
	candidates := make([]string, 0, len(matches))
	for _, t := range matches {
		candidates = append(candidates, fmt.Sprintf("  %s  %s (%s)", strVal(t, "id"), strVal(t, "name"), strVal(t, "kind")))
	}
	return "", "", fmt.Errorf("multiple templates named %q; use an ID instead:\n%s", name, strings.Join(candidates, "\n"))
}

// templateObject returns the object stored under key, or nil when the field
// is missing or is not an object.
func templateObject(m map[string]any, key string) map[string]any {
	object, _ := m[key].(map[string]any)
	return object
}

// templateObjects returns the objects in the array stored under key.
func templateObjects(m map[string]any, key string) []map[string]any {
	items, _ := m[key].([]any)
	objects := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if object, ok := item.(map[string]any); ok {
			objects = append(objects, object)
		}
	}
	return objects
}

// templateRequestError wraps the failure of a request that changes templates.
// A 403 that carries a sentence is reported with that sentence, because the
// CLI's generic permission message would hide the reason the server gives,
// such as a runtime the caller cannot use. The HTTP status stays reachable
// through the returned error, so the exit code is still the one for a 403.
func templateRequestError(step string, err error) error {
	err = fmt.Errorf("%s: %w", step, err)
	var httpErr *cli.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusForbidden {
		return err
	}
	if msg := cli.ServerMessage(err); msg != "" {
		return cli.WithUserMessage(step+": "+msg, err)
	}
	return err
}

func printTemplateStored(label string, result map[string]any) {
	template := templateObject(result, "template")
	fmt.Printf("%s: %s (%s) (%s, %s agents, %s skills)\n", label,
		strVal(template, "name"), strVal(template, "id"), strVal(template, "kind"),
		strVal(template, "member_count"), strVal(template, "skill_count"))
	printTemplateNotices(result)
}

func printTemplateNotices(result map[string]any) {
	for _, notice := range templateObjects(result, "notices") {
		fmt.Printf("  %s\n", strVal(notice, "message"))
	}
}

func init() {
	templateListCmd.Flags().String("kind", "", "Filter by kind: agent or squad (default: all)")
	templateListCmd.Flags().String("output", "table", "Output format: table or json")

	templateShowCmd.Flags().String("output", "table", "Output format: table or json")

	templateSaveCmd.Flags().String("from-agent", "", "Agent to save as a template (name or ID)")
	templateSaveCmd.Flags().String("from-squad", "", "Squad to save as a template (name or ID)")
	templateSaveCmd.Flags().String("name", "", "Template name (default: the source's name)")
	templateSaveCmd.Flags().String("description", "", "Template description")
	templateSaveCmd.Flags().String("output", "json", "Output format: table or json")

	templateImportCmd.Flags().String("file", "", "Path to a .squad package file (required)")
	templateImportCmd.Flags().String("name", "", "Template name (default: the package's SQUAD.md name)")
	templateImportCmd.Flags().String("output", "json", "Output format: table or json")

	templateExportCmd.Flags().StringP("out", "o", "", "Output .squad file path (default: ./<name>.squad)")
	templateExportCmd.Flags().String("output", "table", "Output format: table or json")

	templateApplyCmd.Flags().String("runtime-id", "", "Runtime every created agent binds to (required)")
	templateApplyCmd.Flags().String("model", "", "Model on the runtime (default: the runtime's default)")
	templateApplyCmd.Flags().String("name", "", "Name for the new squad or agent (default: the template's name)")
	templateApplyCmd.Flags().String("skill-conflict", "reuse", "Same-name skill strategy: reuse, rename, or fail")
	templateApplyCmd.Flags().String("agent-name-conflict", "rename", "Same-name agent strategy: rename or fail")
	templateApplyCmd.Flags().String("output", "json", "Output format: table or json")

	templateDeleteCmd.Flags().String("output", "table", "Output format: table or json")

	templateCmd.AddCommand(templateListCmd)
	templateCmd.AddCommand(templateShowCmd)
	templateCmd.AddCommand(templateSaveCmd)
	templateCmd.AddCommand(templateImportCmd)
	templateCmd.AddCommand(templateExportCmd)
	templateCmd.AddCommand(templateApplyCmd)
	templateCmd.AddCommand(templateDeleteCmd)
}
