package squadpack

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/multica-ai/multica/server/internal/skill"
)

// Limits a template package must stay within when it is read into memory.
const (
	MaxPackageAgents = 50
	MaxPackageSkills = 100
	MaxPackageFiles  = 500
)

// MaxDescriptionLength is the longest description the SQUAD.md or an agent
// member of a package may carry; the description of a template and of an
// agent have the same limit.
const MaxDescriptionLength = 255

// SecretPresenceFile is the optional package-root file that records which
// secret-bearing fields the source agents had, by handle and field name only.
const SecretPresenceFile = "multica-template.json"

// ErrPackageLimit marks a package beyond one of the limits above or
// MaxExtractBytes; every other parse error describes malformed content.
var ErrPackageLimit = errors.New("squad package exceeds a limit")

// SecretPresence is the secret-field record of one agent member.
type SecretPresence struct {
	Handle       string
	SecretFields []string
}

// Parsed is a .squad package read into memory. URLSkills lists the distinct
// skills the members reference by URL, in the order the members name them.
// Secrets holds one entry per agent member whose record names a field.
type Parsed struct {
	Blueprint Blueprint
	URLSkills []string
	Secrets   []SecretPresence
}

type presenceEntry struct {
	Handle       string   `json:"handle"`
	SecretFields []string `json:"secret_fields"`
}

type presenceDocument struct {
	Format  string          `json:"format"`
	Version int             `json:"version"`
	Agents  []presenceEntry `json:"agents"`
}

const presenceFormat = "multica.template-presence"

// secretFieldOrder lists the fields a presence record may name, in the order
// they are reported.
var secretFieldOrder = []string{"custom_env", "custom_args", "mcp_config", "runtime_config"}

// RenderSecretPresence serializes presence as the package-root sidecar. A
// member with no field is left out.
func RenderSecretPresence(presence []SecretPresence) (string, error) {
	doc := presenceDocument{Format: presenceFormat, Version: 1}
	for _, p := range presence {
		if len(p.SecretFields) > 0 {
			doc.Agents = append(doc.Agents, presenceEntry{Handle: p.Handle, SecretFields: p.SecretFields})
		}
	}
	if len(doc.Agents) == 0 {
		doc.Agents = []presenceEntry{}
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(out) + "\n", nil
}

var packageFrontmatterRe = regexp.MustCompile(`(?s)\A---\r?\n(.*?\r?\n)---[^\S\n]*\n?`)

// splitFrontmatter divides a Markdown document with YAML frontmatter into the
// frontmatter block and the trimmed body.
func splitFrontmatter(doc string) (frontmatter, body string, ok bool) {
	loc := packageFrontmatterRe.FindStringSubmatchIndex(doc)
	if loc == nil {
		return "", "", false
	}
	return doc[loc[2]:loc[3]], strings.TrimSpace(doc[loc[1]:]), true
}

// ParseZip reads a .squad package into a Blueprint. It accepts the layout
// RenderFiles writes, rooted at the shallowest SQUAD.md, and rejects symlinks,
// unsafe paths, file names and content that are not UTF-8 text, squad and
// agent descriptions beyond MaxDescriptionLength and packages beyond the
// limits. An error wrapping ErrPackageLimit reports a size or count limit; any
// other error is malformed content.
func ParseZip(zipBytes []byte) (*Parsed, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("invalid squad package: %w", err)
	}
	files, err := readPackageFiles(zr)
	if err != nil {
		return nil, err
	}
	squadDoc, root, err := locateSquadDoc(files)
	if err != nil {
		return nil, err
	}
	frontmatter, squadBody, ok := splitFrontmatter(files[squadDoc])
	if !ok {
		return nil, fmt.Errorf("%s has no YAML frontmatter", squadDoc)
	}
	var fm squadFrontmatter
	if err := yaml.Unmarshal([]byte(frontmatter), &fm); err != nil {
		return nil, fmt.Errorf("%s has invalid frontmatter: %w", squadDoc, err)
	}
	fm.Name = strings.TrimSpace(fm.Name)
	if fm.Name == "" {
		return nil, fmt.Errorf("%s has no name", squadDoc)
	}
	if descriptionTooLong(fm.Description) {
		return nil, fmt.Errorf("%s has a description longer than %d characters", squadDoc, MaxDescriptionLength)
	}

	members, err := parsePackageMembers(fm.Members, files, root)
	if err != nil {
		return nil, err
	}
	bundled, err := parsePackageSkills(files, root)
	if err != nil {
		return nil, err
	}
	var urlSkills []string
	seenURLSkills := map[string]struct{}{}
	for _, m := range members {
		for _, ref := range m.Skills {
			if !isURLSkillRef(ref) {
				continue
			}
			if _, seen := seenURLSkills[ref]; !seen {
				seenURLSkills[ref] = struct{}{}
				urlSkills = append(urlSkills, ref)
			}
		}
	}
	if skillCount := len(bundled) + len(urlSkills); skillCount > MaxPackageSkills {
		return nil, limitError("skills", skillCount, MaxPackageSkills)
	}

	handoff := fm.Mode
	if handoff != "direct" {
		handoff = "leader"
	}
	slug := ""
	if root != "" {
		slug = path.Base(root)
	}
	return &Parsed{
		Blueprint: Blueprint{
			Slug:         Slugify(slug, Slugify(fm.Name, "squad")),
			Name:         fm.Name,
			Description:  fm.Description,
			HandoffMode:  handoff,
			Avatar:       PortableAvatar(fm.Avatar),
			Instructions: squadBody,
			Members:      members,
			Skills:       bundled,
		},
		URLSkills: urlSkills,
		Secrets:   readSecretPresence(files, root, members),
	}, nil
}

func limitError(subject string, actual, limit int) error {
	return fmt.Errorf("%w: %d %s, the limit is %d", ErrPackageLimit, actual, subject, limit)
}

// ZipEntries writes entries as a deterministic ZIP archive with the entry
// conventions of WriteZip: entries ordered by path, the fixed timestamp of
// 2026-01-01, mode 0644 and Deflate compression.
func ZipEntries(entries []FileEntry) ([]byte, error) {
	ordered := make([]FileEntry, len(entries))
	copy(ordered, entries)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Path < ordered[j].Path })

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fixedTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, entry := range ordered {
		header := &zip.FileHeader{Name: entry.Path, Method: zip.Deflate, Modified: fixedTime}
		header.SetMode(0o644)
		writer, err := zw.CreateHeader(header)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(writer, entry.Content); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// RenamePackage returns the package with the name in its SQUAD.md replaced by
// name. Every other file is kept as it is, and so is the rest of the SQUAD.md
// frontmatter. The result is parsed before it is returned, so a package that
// cannot carry the new name is an error instead of a damaged template.
func RenamePackage(zipBytes []byte, name string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("invalid squad package: %w", err)
	}
	files, err := readPackageFiles(zr)
	if err != nil {
		return nil, err
	}
	doc, _, err := locateSquadDoc(files)
	if err != nil {
		return nil, err
	}
	block := packageFrontmatterRe.FindStringSubmatchIndex(files[doc])
	if block == nil {
		return nil, fmt.Errorf("%s has no YAML frontmatter", doc)
	}
	frontmatter, err := renamedFrontmatter(files[doc][block[2]:block[3]], name)
	if err != nil {
		return nil, fmt.Errorf("%s %s", doc, err)
	}
	files[doc] = files[doc][:block[2]] + frontmatter + "\n" + files[doc][block[3]:]

	entries := make([]FileEntry, 0, len(files))
	for file, content := range files {
		entries = append(entries, FileEntry{Path: file, Content: content})
	}
	out, err := ZipEntries(entries)
	if err != nil {
		return nil, err
	}
	parsed, err := ParseZip(out)
	if err != nil {
		return nil, err
	}
	if parsed.Blueprint.Name != name {
		return nil, fmt.Errorf("%s does not carry the name %q", doc, name)
	}
	return out, nil
}

// renamedFrontmatter returns the YAML frontmatter block frontmatter with its
// name entry set to name; every other entry keeps its text.
func renamedFrontmatter(frontmatter, name string) (string, error) {
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(frontmatter), &node); err != nil {
		return "", fmt.Errorf("has invalid frontmatter: %w", err)
	}
	if len(node.Content) != 1 || node.Content[0].Kind != yaml.MappingNode {
		return "", errors.New("has invalid frontmatter: the top level is not a mapping")
	}
	mapping := node.Content[0]
	replacement := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}
	replaced := false
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == "name" {
			mapping.Content[i+1] = replacement
			replaced = true
		}
	}
	if !replaced {
		return "", errors.New("has no name entry")
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&node); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func descriptionTooLong(description string) bool {
	return utf8.RuneCountInString(description) > MaxDescriptionLength
}

func isURLSkillRef(ref string) bool {
	return strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://")
}

// readPackageFiles loads every non-directory entry once it has passed the
// safety checks, keyed by path.
func readPackageFiles(zr *zip.Reader) (map[string]string, error) {
	count := 0
	for _, f := range zr.File {
		if !f.FileInfo().IsDir() {
			count++
		}
	}
	if count > MaxPackageFiles {
		return nil, limitError("files", count, MaxPackageFiles)
	}
	files := make(map[string]string, count)
	var total int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !utf8.ValidString(f.Name) || strings.ContainsRune(f.Name, '\x00') {
			return nil, fmt.Errorf("file name %q in the squad package is not UTF-8 text", f.Name)
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("symlinks are not allowed in a squad package: %s", f.Name)
		}
		if !skill.IsSafeFilePath(f.Name) {
			return nil, fmt.Errorf("unsafe path in squad package: %s", f.Name)
		}
		if _, dup := files[f.Name]; dup {
			return nil, fmt.Errorf("duplicate file in squad package: %s", f.Name)
		}
		data, err := readPackageFile(f, MaxExtractBytes-total)
		if err != nil {
			return nil, err
		}
		total += int64(len(data))
		if total > MaxExtractBytes {
			return nil, fmt.Errorf("%w: %d unpacked bytes, the limit is %d", ErrPackageLimit, total, MaxExtractBytes)
		}
		if !utf8.ValidString(data) || strings.ContainsRune(data, '\x00') {
			return nil, fmt.Errorf("file %s in the squad package is not UTF-8 text", f.Name)
		}
		files[f.Name] = data
	}
	return files, nil
}

// readPackageFile reads one entry and fails with ErrPackageLimit once it would
// push the package past the byte budget in remaining.
func readPackageFile(f *zip.File, remaining int64) (string, error) {
	rc, err := f.Open()
	if err != nil {
		return "", fmt.Errorf("read %s: %w", f.Name, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, remaining+1))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", f.Name, err)
	}
	if int64(len(data)) > remaining {
		return "", fmt.Errorf("%w: more than %d unpacked bytes", ErrPackageLimit, MaxExtractBytes)
	}
	return string(data), nil
}

// locateSquadDoc returns the shallowest SQUAD.md and its directory, which is
// "" for a flat package.
func locateSquadDoc(files map[string]string) (doc, root string, err error) {
	candidates := make([]string, 0, 1)
	for name := range files {
		if path.Base(name) == "SQUAD.md" {
			candidates = append(candidates, name)
		}
	}
	if len(candidates) == 0 {
		return "", "", errors.New("squad package has no SQUAD.md")
	}
	sort.Strings(candidates)
	doc = candidates[0]
	for _, c := range candidates[1:] {
		if strings.Count(c, "/") < strings.Count(doc, "/") {
			doc = c
		}
	}
	if dir := path.Dir(doc); dir != "." {
		root = dir
	}
	return doc, root, nil
}

func parsePackageMembers(entries []squadMemberManifest, files map[string]string, root string) ([]Member, error) {
	prefix := ""
	if root != "" {
		prefix = root + "/"
	}
	handles := make(map[string]struct{}, len(entries))
	agents := 0
	members := make([]Member, 0, len(entries))
	for i, entry := range entries {
		if (entry.Agent == "") == (entry.Human == "") {
			return nil, fmt.Errorf("SQUAD.md member %d must name either an agent file or a human slot", i+1)
		}
		handle := strings.TrimSpace(entry.Human)
		if entry.Human == "" {
			handle = strings.TrimSpace(entry.Handle)
		}
		if handle == "" {
			return nil, fmt.Errorf("SQUAD.md member %d has no handle", i+1)
		}
		if _, dup := handles[handle]; dup {
			return nil, fmt.Errorf("SQUAD.md uses handle %q more than once", handle)
		}
		handles[handle] = struct{}{}
		role := strings.TrimSpace(entry.Role)
		if entry.Human != "" {
			if entry.Human != handle {
				return nil, fmt.Errorf("SQUAD.md member %d names human slot %q under handle %q", i+1, entry.Human, handle)
			}
			members = append(members, Member{Kind: "human", Handle: handle, Role: role})
			continue
		}
		agents++
		member, err := parsePackageAgent(entry, handle, role, files, prefix)
		if err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	if agents > MaxPackageAgents {
		return nil, limitError("agent members", agents, MaxPackageAgents)
	}
	if agents == 0 {
		return nil, errors.New("SQUAD.md declares no agent member")
	}
	return members, nil
}

func parsePackageAgent(entry squadMemberManifest, handle, role string, files map[string]string, prefix string) (Member, error) {
	member := Member{Kind: "agent", Handle: handle, Role: role, Leader: entry.Leader}
	fileRef := path.Join(prefix, entry.Agent)
	if !strings.HasPrefix(fileRef, prefix) || fileRef == prefix {
		return member, fmt.Errorf("member %s points outside the package: %s", handle, entry.Agent)
	}
	doc, ok := files[fileRef]
	if !ok {
		return member, fmt.Errorf("member file %s is missing from the package", entry.Agent)
	}
	frontmatter, body, ok := splitFrontmatter(doc)
	if !ok {
		return member, fmt.Errorf("member file %s has no YAML frontmatter", entry.Agent)
	}
	var af agentFrontmatter
	if err := yaml.Unmarshal([]byte(frontmatter), &af); err != nil {
		return member, fmt.Errorf("member file %s has invalid frontmatter: %w", entry.Agent, err)
	}
	member.Name = strings.TrimSpace(af.Name)
	if member.Name == "" {
		return member, fmt.Errorf("member file %s has no name", entry.Agent)
	}
	member.Description = af.Description
	if descriptionTooLong(member.Description) {
		return member, fmt.Errorf("member file %s has a description longer than %d characters", entry.Agent, MaxDescriptionLength)
	}
	member.Avatar = PortableAvatar(af.Avatar)
	member.Instructions = body
	member.ConversationStarters = af.ConversationStarters
	for _, ref := range af.Skills {
		ref = strings.TrimSpace(ref)
		if isURLSkillRef(ref) {
			member.Skills = append(member.Skills, ref)
			continue
		}
		slug, bundled := strings.CutPrefix(ref, "./skills/")
		if !bundled || slug == "" || path.Clean(slug) != slug {
			return member, fmt.Errorf("member file %s references skill %q, which is neither ./skills/<name> nor a URL", entry.Agent, ref)
		}
		if _, ok := files[prefix+"skills/"+slug+"/SKILL.md"]; !ok {
			return member, fmt.Errorf("member file %s references skill %q, which the package does not carry", entry.Agent, slug)
		}
		member.Skills = append(member.Skills, ref)
	}
	return member, nil
}

func parsePackageSkills(files map[string]string, root string) ([]BundledSkill, error) {
	prefix := "skills/"
	if root != "" {
		prefix = root + "/skills/"
	}
	bySlug := map[string]*BundledSkill{}
	for name, content := range files {
		rel, ok := strings.CutPrefix(name, prefix)
		if !ok {
			continue
		}
		slug, rest, _ := strings.Cut(rel, "/")
		if rest != "SKILL.md" {
			continue
		}
		skillName, description := skill.ParseSkillFrontmatter(content)
		if skillName == "" {
			skillName = slug
		}
		bySlug[slug] = &BundledSkill{Slug: slug, Name: skillName, Description: description, Content: content}
	}
	names := make([]string, 0, len(bySlug))
	for slug, bundled := range bySlug {
		names = append(names, bundled.Name)
		for name, content := range files {
			rel, ok := strings.CutPrefix(name, prefix+slug+"/")
			if !ok || rel == "SKILL.md" {
				continue
			}
			bundled.Files = append(bundled.Files, SkillFile{Path: rel, Content: content})
		}
	}
	sort.Strings(names)
	for i := 1; i < len(names); i++ {
		if names[i] == names[i-1] {
			return nil, fmt.Errorf("the package carries two skills named %q", names[i])
		}
	}
	bundled := make([]BundledSkill, 0, len(bySlug))
	for _, s := range bySlug {
		sort.Slice(s.Files, func(i, j int) bool { return s.Files[i].Path < s.Files[j].Path })
		if s.Files == nil {
			s.Files = []SkillFile{}
		}
		bundled = append(bundled, *s)
	}
	sort.Slice(bundled, func(i, j int) bool { return bundled[i].Slug < bundled[j].Slug })
	return bundled, nil
}

// readSecretPresence returns the sidecar records of the package's agent
// members. A missing or unreadable sidecar, as in a package exported without
// one, yields no record.
func readSecretPresence(files map[string]string, root string, members []Member) []SecretPresence {
	raw, ok := files[path.Join(root, SecretPresenceFile)]
	if !ok {
		return nil
	}
	var doc presenceDocument
	if err := json.Unmarshal([]byte(raw), &doc); err != nil || doc.Format != presenceFormat || doc.Version != 1 {
		return nil
	}
	isAgent := make(map[string]struct{}, len(members))
	for _, m := range members {
		if m.Kind == "agent" {
			isAgent[m.Handle] = struct{}{}
		}
	}
	var presence []SecretPresence
	for _, entry := range doc.Agents {
		if _, ok := isAgent[entry.Handle]; !ok {
			continue
		}
		named := make(map[string]struct{}, len(entry.SecretFields))
		for _, field := range entry.SecretFields {
			named[field] = struct{}{}
		}
		var fields []string
		for _, field := range secretFieldOrder {
			if _, ok := named[field]; ok {
				fields = append(fields, field)
			}
		}
		if len(fields) > 0 {
			presence = append(presence, SecretPresence{Handle: entry.Handle, SecretFields: fields})
		}
	}
	return presence
}
