package squadpack

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
	"testing"
)

func zipFiles(t *testing.T, files map[string]string) []byte {
	t.Helper()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := w.Write([]byte(files[name])); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func zipBlueprint(t *testing.T, bp Blueprint, extra map[string]string) []byte {
	t.Helper()
	entries, err := RenderFiles(bp)
	if err != nil {
		t.Fatalf("render blueprint: %v", err)
	}
	files := make(map[string]string, len(entries)+len(extra))
	for _, entry := range entries {
		files[entry.Path] = entry.Content
	}
	for name, content := range extra {
		files[name] = content
	}
	return zipFiles(t, files)
}

func withFile(files map[string]string, name, content string) map[string]string {
	out := make(map[string]string, len(files)+1)
	for k, v := range files {
		out[k] = v
	}
	out[name] = content
	return out
}

var sampleBlueprint = Blueprint{
	Slug:         "delivery",
	Name:         "Delivery Squad",
	Description:  "Ships work.",
	HandoffMode:  "direct",
	Avatar:       "emoji:🚀",
	Instructions: "@delivery-lead assigns issues to @delivery-engineer. Approve with @approver and follow `$checklist`.",
	Members: []Member{
		{
			Kind: "agent", Handle: "delivery-lead", Role: "Squad Leader", Leader: true,
			Name: "Delivery Lead", Description: "Assigns work.", Avatar: "emoji:🔧",
			Instructions:         "Talk to @delivery-engineer and @approver.",
			ConversationStarters: []ConversationStarter{{Label: "Plan", Prompt: "Plan @delivery-engineer's week."}},
			Skills:               []string{"./skills/checklist", "https://github.com/example/skills/tree/main/skills/creator"},
		},
		{Kind: "agent", Handle: "delivery-engineer", Name: "Engineer", Instructions: "Build it."},
		{Kind: "human", Handle: "approver", Role: "Decision Maker"},
	},
	Skills: []BundledSkill{{
		Slug:        "checklist",
		Name:        "checklist",
		Description: "Before shipping.",
		Content:     "---\nname: checklist\ndescription: Before shipping.\n---\n\n# Checklist\n",
		Files:       []SkillFile{{Path: "references/notes.md", Content: "Notes with @approver."}},
	}},
}

func TestParseZipReadsAPackagedBlueprint(t *testing.T) {
	sidecar, err := RenderSecretPresence([]SecretPresence{
		{Handle: "delivery-lead", SecretFields: []string{"custom_env", "mcp_config"}},
		{Handle: "delivery-engineer"},
	})
	if err != nil {
		t.Fatalf("render presence: %v", err)
	}
	parsed, err := ParseZip(zipBlueprint(t, sampleBlueprint, map[string]string{"delivery/multica-template.json": sidecar}))
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	bp := parsed.Blueprint
	if bp.Slug != "delivery" || bp.Name != "Delivery Squad" || bp.Description != "Ships work." ||
		bp.HandoffMode != "direct" || bp.Avatar != "emoji:🚀" {
		t.Fatalf("squad fields: %+v", bp)
	}
	if bp.Instructions != sampleBlueprint.Instructions {
		t.Fatalf("instructions: %q", bp.Instructions)
	}
	if len(bp.Members) != 3 || len(bp.Skills) != 1 {
		t.Fatalf("members=%d skills=%d", len(bp.Members), len(bp.Skills))
	}
	lead := bp.Members[0]
	if !lead.Leader || lead.Role != "Squad Leader" || lead.Description != "Assigns work." || lead.Avatar != "emoji:🔧" ||
		len(lead.ConversationStarters) != 1 || lead.ConversationStarters[0].Prompt != "Plan @delivery-engineer's week." ||
		strings.Join(lead.Skills, ",") != "./skills/checklist,https://github.com/example/skills/tree/main/skills/creator" {
		t.Fatalf("lead member: %+v", lead)
	}
	if got := bp.Members[2]; got.Kind != "human" || got.Handle != "approver" || got.Role != "Decision Maker" {
		t.Fatalf("human member: %+v", got)
	}
	bundled := bp.Skills[0]
	if bundled.Name != "checklist" || bundled.Description != "Before shipping." ||
		len(bundled.Files) != 1 || bundled.Files[0].Path != "references/notes.md" {
		t.Fatalf("bundled skill: %+v", bundled)
	}
	if len(parsed.Secrets) != 1 || parsed.Secrets[0].Handle != "delivery-lead" ||
		strings.Join(parsed.Secrets[0].SecretFields, ",") != "custom_env,mcp_config" {
		t.Fatalf("secret presence: %+v", parsed.Secrets)
	}
}

func TestParseZipAcceptsAFlatLayout(t *testing.T) {
	files := map[string]string{
		"SQUAD.md":             "---\nname: Solo\nmode: leader\nmembers:\n  - agent: ./agents/solo.md\n    handle: solo\n    leader: true\n---\n",
		"agents/solo.md":       "---\nname: Solo\navatar: https://example.com/a.png\n---\nWork alone.\n",
		"skills/tool/SKILL.md": "# Tool\n",
	}
	parsed, err := ParseZip(zipFiles(t, files))
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	bp := parsed.Blueprint
	if bp.Slug != "solo" || bp.HandoffMode != "leader" || len(bp.Members) != 1 || !bp.Members[0].Leader ||
		bp.Members[0].Avatar != "" || bp.Members[0].Instructions != "Work alone." {
		t.Fatalf("flat package: %+v", bp)
	}
	if len(bp.Skills) != 1 || bp.Skills[0].Name != "tool" || bp.Skills[0].Content != "# Tool\n" || len(bp.Skills[0].Files) != 0 {
		t.Fatalf("a skill without frontmatter takes its directory name: %+v", bp.Skills)
	}
}

func TestParseZipReadsOnlyKnownSecretPresence(t *testing.T) {
	cases := map[string][]SecretPresence{
		"not json":           nil,
		`{"format":"other"}`: nil,
		`{"format":"multica.template-presence","version":2}`: nil,
		`{"format":"multica.template-presence","version":1,"agents":[
		   {"handle":"solo","secret_fields":["runtime_config","api_key","custom_env","custom_env"]},
		   {"handle":"ghost","secret_fields":["mcp_config"]}]}`: {
			{Handle: "solo", SecretFields: []string{"custom_env", "runtime_config"}},
		},
	}
	for sidecar, want := range cases {
		files := map[string]string{
			"SQUAD.md":         "---\nname: Solo\nmembers:\n  - agent: ./agents/solo.md\n    handle: solo\n---\n",
			"agents/solo.md":   "---\nname: Solo\n---\n",
			SecretPresenceFile: sidecar,
		}
		parsed, err := ParseZip(zipFiles(t, files))
		if err != nil {
			t.Fatalf("ParseZip with sidecar %s: %v", sidecar, err)
		}
		got := parsed.Secrets
		if len(got) != len(want) {
			t.Fatalf("sidecar %s: presence = %+v, want %+v", sidecar, got, want)
		}
		for i := range want {
			if got[i].Handle != want[i].Handle || strings.Join(got[i].SecretFields, ",") != strings.Join(want[i].SecretFields, ",") {
				t.Fatalf("sidecar %s: presence = %+v, want %+v", sidecar, got, want)
			}
		}
	}
}

func TestParseZipRejectsMalformedPackages(t *testing.T) {
	valid := map[string]string{
		"squad/SQUAD.md":    "---\nname: Squad\nmembers:\n  - agent: ./agents/a.md\n    handle: a\n    leader: true\n---\n",
		"squad/agents/a.md": "---\nname: A\n---\nDo it.\n",
	}
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"no SQUAD.md", map[string]string{"squad/agents/a.md": "---\nname: A\n---\n"}, "no SQUAD.md"},
		{"path traversal", withFile(valid, "../escape.md", "x"), "unsafe path"},
		{"absolute path", withFile(valid, "/etc/passwd", "x"), "unsafe path"},
		{"backslash path", withFile(valid, `squad\agents\b.md`, "x"), "unsafe path"},
		{"non-text file", withFile(valid, "squad/skills/a/blob.bin", "\xff\xfe\x00"), "not UTF-8"},
		{"missing member file", map[string]string{
			"squad/SQUAD.md": "---\nname: Squad\nmembers:\n  - agent: ./agents/missing.md\n    handle: a\n---\n",
		}, "is missing from the package"},
		{"member file outside the package", map[string]string{
			"squad/SQUAD.md": "---\nname: Squad\nmembers:\n  - agent: ../outside.md\n    handle: a\n---\n",
			"outside.md":     "---\nname: A\n---\n",
		}, "points outside the package"},
		{"unknown skill reference", withFile(valid, "squad/agents/a.md", "---\nname: A\nskills:\n  - some-skill\n---\n"), "neither ./skills/<name> nor a URL"},
		{"skill reference without content", withFile(valid, "squad/agents/a.md", "---\nname: A\nskills:\n  - ./skills/gone\n---\n"), "does not carry"},
		{
			"two skills with one name",
			withFile(withFile(valid, "squad/skills/b/SKILL.md", "---\nname: dup\n---\n"),
				"squad/skills/c/SKILL.md", "---\nname: dup\n---\n"),
			"two skills named",
		},
		{"nameless SQUAD.md", withFile(valid, "squad/SQUAD.md", "---\nmembers:\n  - agent: ./agents/a.md\n    handle: a\n---\n"), "has no name"},
		{"frontmatter without YAML", withFile(valid, "squad/SQUAD.md", "---\nmembers: [\n---\n"), "invalid frontmatter"},
		{"no agent member", withFile(valid, "squad/SQUAD.md", "---\nname: Squad\nmembers:\n  - human: approver\n---\n"), "declares no agent member"},
		{"member without a handle", withFile(valid, "squad/SQUAD.md", "---\nname: Squad\nmembers:\n  - agent: ./agents/a.md\n---\n"), "has no handle"},
		{"handle reused", withFile(valid, "squad/SQUAD.md", "---\nname: Squad\nmembers:\n  - agent: ./agents/a.md\n    handle: a\n  - human: a\n---\n"), "more than once"},
		{"squad description beyond the limit", withFile(valid, "squad/SQUAD.md", "---\nname: Squad\ndescription: "+strings.Repeat("d", MaxDescriptionLength+1)+"\nmembers:\n  - agent: ./agents/a.md\n    handle: a\n---\n"),
			"SQUAD.md has a description longer than"},
		{"member description beyond the limit", withFile(valid, "squad/agents/a.md", "---\nname: A\ndescription: "+strings.Repeat("d", MaxDescriptionLength+1)+"\n---\n"), "description longer than"},
		{"file name that is not UTF-8", withFile(valid, "squad/agents/b\xff.md", "x"), "is not UTF-8 text"},
		{"file name with a NUL byte", withFile(valid, "squad/agents/b\x00.md", "x"), "is not UTF-8 text"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseZip(zipFiles(t, tc.files))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseZip error = %v, want it to contain %q", err, tc.want)
			}
			if errors.Is(err, ErrPackageLimit) {
				t.Fatalf("malformed content reported as a limit: %v", err)
			}
		})
	}
}

func TestParseZipRejectsSymlinks(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	header := &zip.FileHeader{Name: "squad/agents/a.md", Method: zip.Deflate}
	header.SetMode(os.ModeSymlink | 0o777)
	if _, err := zw.CreateHeader(header); err != nil {
		t.Fatalf("create symlink entry: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if _, err := ParseZip(buf.Bytes()); err == nil || !strings.Contains(err.Error(), "symlinks are not allowed") {
		t.Fatalf("ParseZip error = %v, want a symlink rejection", err)
	}
}

func TestParseZipRejectsDuplicateEntries(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, content := range []string{"---\nname: A\n---\n", "---\nname: B\n---\n"} {
		w, err := zw.Create("squad/agents/a.md")
		if err != nil {
			t.Fatalf("create zip entry: %v", err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write zip entry: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if _, err := ParseZip(buf.Bytes()); err == nil || !strings.Contains(err.Error(), "duplicate file") {
		t.Fatalf("ParseZip error = %v, want a duplicate-entry rejection", err)
	}
}

func TestParseZipReportsLimits(t *testing.T) {
	squadDoc := "---\nname: Squad\nmembers:\n  - agent: ./agents/a.md\n    handle: a\n---\n"

	files := map[string]string{"squad/SQUAD.md": squadDoc}
	for i := 0; i < MaxPackageFiles; i++ {
		files["squad/notes/n"+strings.Repeat("x", i)+".txt"] = "note"
	}
	if _, err := ParseZip(zipFiles(t, files)); !errors.Is(err, ErrPackageLimit) || !strings.Contains(err.Error(), "files") {
		t.Fatalf("file limit: %v", err)
	}

	files = map[string]string{"squad/SQUAD.md": squadDoc, "squad/agents/a.md": "---\nname: A\n---\n"}
	for i := 0; i <= MaxPackageSkills; i++ {
		files["squad/skills/s"+strings.Repeat("x", i)+"/SKILL.md"] = "# Skill\n"
	}
	if _, err := ParseZip(zipFiles(t, files)); !errors.Is(err, ErrPackageLimit) || !strings.Contains(err.Error(), "skills") {
		t.Fatalf("skill limit: %v", err)
	}

	var members strings.Builder
	files = map[string]string{}
	for i := 0; i <= MaxPackageAgents; i++ {
		handle := "a" + strings.Repeat("x", i)
		members.WriteString("  - agent: ./agents/" + handle + ".md\n    handle: " + handle + "\n")
		files["squad/agents/"+handle+".md"] = "---\nname: A\n---\n"
	}
	files["squad/SQUAD.md"] = "---\nname: Squad\nmembers:\n" + members.String() + "---\n"
	if _, err := ParseZip(zipFiles(t, files)); !errors.Is(err, ErrPackageLimit) || !strings.Contains(err.Error(), "agent members") {
		t.Fatalf("agent limit: %v", err)
	}

	files = map[string]string{
		"squad/SQUAD.md":    squadDoc,
		"squad/agents/a.md": "---\nname: A\n---\n",
		"squad/big.txt":     strings.Repeat("a", MaxExtractBytes),
	}
	if _, err := ParseZip(zipFiles(t, files)); !errors.Is(err, ErrPackageLimit) || !strings.Contains(err.Error(), "unpacked bytes") {
		t.Fatalf("byte limit: %v", err)
	}

	if _, err := ParseZip([]byte("not a zip")); err == nil || errors.Is(err, ErrPackageLimit) {
		t.Fatalf("non-zip input: %v", err)
	}
}

func readZipFiles(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	files := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, err)
		}
		content, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read zip entry %s: %v", f.Name, err)
		}
		files[f.Name] = string(content)
	}
	return files
}

func TestZipEntriesWritesWhatWriteZipWrites(t *testing.T) {
	entries, err := RenderFiles(sampleBlueprint)
	if err != nil {
		t.Fatalf("render blueprint: %v", err)
	}
	var streamed bytes.Buffer
	if err := WriteZip(&streamed, sampleBlueprint); err != nil {
		t.Fatalf("WriteZip: %v", err)
	}
	zipped, err := ZipEntries(entries)
	if err != nil {
		t.Fatalf("ZipEntries: %v", err)
	}
	if !bytes.Equal(zipped, streamed.Bytes()) {
		t.Fatalf("ZipEntries and WriteZip wrote different archives: %d and %d bytes", len(zipped), streamed.Len())
	}

	reversed := make([]FileEntry, len(entries))
	for i, entry := range entries {
		reversed[len(entries)-1-i] = entry
	}
	again, err := ZipEntries(reversed)
	if err != nil {
		t.Fatalf("ZipEntries: %v", err)
	}
	if !bytes.Equal(again, zipped) {
		t.Fatal("ZipEntries depends on the order of its entries")
	}
}

func TestRenamePackageChangesOnlyTheName(t *testing.T) {
	sidecar, err := RenderSecretPresence([]SecretPresence{{Handle: "delivery-lead", SecretFields: []string{"custom_env"}}})
	if err != nil {
		t.Fatalf("render presence: %v", err)
	}
	pkg := zipBlueprint(t, sampleBlueprint, map[string]string{"delivery/multica-template.json": sidecar})
	before := readZipFiles(t, pkg)

	renamed, err := RenamePackage(pkg, "New Delivery Squad")
	if err != nil {
		t.Fatalf("RenamePackage: %v", err)
	}
	after := readZipFiles(t, renamed)
	wantDoc := strings.Replace(before["delivery/SQUAD.md"], "name: Delivery Squad", "name: New Delivery Squad", 1)
	if after["delivery/SQUAD.md"] != wantDoc {
		t.Fatalf("SQUAD.md after the rename:\n%s\nwant:\n%s", after["delivery/SQUAD.md"], wantDoc)
	}
	if len(after) != len(before) {
		t.Fatalf("the rename changed the number of files from %d to %d", len(before), len(after))
	}
	for name, content := range before {
		if name != "delivery/SQUAD.md" && after[name] != content {
			t.Errorf("%s changed in the rename:\n%s", name, after[name])
		}
	}
	parsed, err := ParseZip(renamed)
	if err != nil {
		t.Fatalf("parse the renamed package: %v", err)
	}
	if parsed.Blueprint.Name != "New Delivery Squad" || len(parsed.Secrets) != 1 || len(parsed.Blueprint.Members) != 3 {
		t.Fatalf("the renamed package reads back as name %q with %d secrets and %d members",
			parsed.Blueprint.Name, len(parsed.Secrets), len(parsed.Blueprint.Members))
	}
}

func TestRenamePackageKeepsTheRestOfTheSquadDoc(t *testing.T) {
	squadDoc := "---\nname: 'Crew'\nversion: 3\nmode: leader\nmembers:\n  - agent: ./agents/a.md\n    handle: a\n---\nDo the work.\n"
	files := map[string]string{"crew/SQUAD.md": squadDoc, "crew/agents/a.md": "---\nname: A\n---\nWork.\n"}

	renamed, err := RenamePackage(zipFiles(t, files), "My Crew: 2")
	if err != nil {
		t.Fatalf("RenamePackage: %v", err)
	}
	after := readZipFiles(t, renamed)
	doc := after["crew/SQUAD.md"]
	if !strings.Contains(doc, "version: 3") || !strings.Contains(doc, "handle: a") ||
		!strings.HasSuffix(doc, "\n---\nDo the work.\n") || strings.Contains(doc, "Crew'") {
		t.Fatalf("SQUAD.md after the rename: %q", doc)
	}
	if after["crew/agents/a.md"] != files["crew/agents/a.md"] {
		t.Fatalf("the agent file changed in the rename: %q", after["crew/agents/a.md"])
	}
	parsed, err := ParseZip(renamed)
	if err != nil {
		t.Fatalf("parse the renamed package: %v", err)
	}
	if parsed.Blueprint.Name != "My Crew: 2" || parsed.Blueprint.HandoffMode != "leader" {
		t.Fatalf("the renamed package reads back as %+v", parsed.Blueprint)
	}

	multiline := withFile(files, "crew/SQUAD.md", "---\nname: >\n  Long\n  Name\nmode: leader\nmembers:\n  - agent: ./agents/a.md\n    handle: a\n---\n")
	if renamed, err = RenamePackage(zipFiles(t, multiline), "Short"); err != nil {
		t.Fatalf("RenamePackage of a name on several lines: %v", err)
	}
	if doc = readZipFiles(t, renamed)["crew/SQUAD.md"]; strings.Contains(doc, "Long") {
		t.Fatalf("the name on several lines is still there: %q", doc)
	}
	if parsed, err = ParseZip(renamed); err != nil {
		t.Fatalf("parse the renamed package: %v", err)
	}
	if parsed.Blueprint.Name != "Short" {
		t.Fatalf("the renamed package reads back as %+v", parsed.Blueprint)
	}

	if _, err := RenamePackage(zipFiles(t, map[string]string{"README.md": "No squad here.\n"}), "New"); err == nil {
		t.Fatal("RenamePackage accepted a package without a SQUAD.md")
	}
}
