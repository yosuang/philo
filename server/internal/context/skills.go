package context

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/yosuang/philo/server/internal/domain"
)

type SkillMeta struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}

func ParseSkillFrontmatter(virtualPath, content string) (SkillMeta, string, error) {
	trimmedPath := strings.TrimSpace(virtualPath)
	if trimmedPath == "" {
		return SkillMeta{}, "", fmt.Errorf("%w: empty skill path", domain.ErrInvalidInput)
	}
	if strings.ContainsRune(trimmedPath, 0) || strings.ContainsRune(trimmedPath, '\\') {
		return SkillMeta{}, "", fmt.Errorf("%w: invalid character in skill path", domain.ErrInvalidInput)
	}
	for _, seg := range strings.Split(trimmedPath, "/") {
		if seg == ".." || seg == "." {
			return SkillMeta{}, "", fmt.Errorf("%w: relative segment in skill path", domain.ErrInvalidInput)
		}
	}

	cleanedPath := trimmedPath
	if strings.HasPrefix(trimmedPath, "/memories") {
		var err error
		cleanedPath, err = domain.NormalizeMemoryPath(trimmedPath)
		if err != nil {
			return SkillMeta{}, "", err
		}
	} else if strings.HasPrefix(trimmedPath, "/") {
		cleanedPath = path.Clean(trimmedPath)
	}

	normalized := strings.TrimPrefix(content, "\uFEFF")
	meta := SkillMeta{
		Name: fallbackSkillName(cleanedPath),
		Path: cleanedPath,
	}

	firstLine, rest, hasNewline := splitLine(normalized)
	if strings.TrimSpace(firstLine) != "---" {
		return meta, normalized, nil
	}
	if !hasNewline {
		return SkillMeta{}, "", fmt.Errorf("%w: unclosed skill frontmatter", domain.ErrInvalidInput)
	}

	var fmLines []string
	closed := false
	cursor := rest
	for {
		line, next, more := splitLine(cursor)
		if strings.TrimSpace(line) == "---" {
			closed = true
			cursor = next
			break
		}
		fmLines = append(fmLines, line)
		if !more {
			break
		}
		cursor = next
	}
	if !closed {
		return SkillMeta{}, "", fmt.Errorf("%w: unclosed skill frontmatter", domain.ErrInvalidInput)
	}

	name, desc := parseSimpleFrontmatterLines(fmLines)
	if name != "" {
		meta.Name = name
	}
	meta.Description = desc

	body := strings.TrimLeft(cursor, "\r\n")
	return meta, body, nil
}

func FormatSkillsIndex(skills []SkillMeta) string {
	if len(skills) == 0 {
		return ""
	}
	ordered := slices.Clone(skills)
	slices.SortFunc(ordered, func(a, b SkillMeta) int {
		if c := cmp.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})

	var b strings.Builder
	b.WriteString("Available skills (load full instructions on demand with memory_read):")
	written := 0
	for _, sk := range ordered {
		name := collapseSingleLine(sk.Name)
		p := collapseSingleLine(sk.Path)
		if name == "" && p == "" {
			continue
		}
		if name == "" {
			name = fallbackSkillName(p)
		}
		desc := collapseSingleLine(sk.Description)
		b.WriteString("\n- ")
		b.WriteString(name)
		if p != "" {
			b.WriteString(" (")
			b.WriteString(p)
			b.WriteString(")")
		}
		if desc != "" {
			b.WriteString(": ")
			b.WriteString(desc)
		}
		written++
	}
	if written == 0 {
		return ""
	}
	return b.String()
}

func splitLine(s string) (line, rest string, hasNewline bool) {
	idx := strings.IndexByte(s, '\n')
	if idx < 0 {
		return strings.TrimSuffix(s, "\r"), "", false
	}
	return strings.TrimSuffix(s[:idx], "\r"), s[idx+1:], true
}

func parseSimpleFrontmatterLines(lines []string) (name, description string) {
	var activeBlockKey string
	var blockParts []string

	flushBlock := func() {
		if activeBlockKey == "" {
			return
		}
		joined := strings.TrimSpace(strings.Join(blockParts, " "))
		switch activeBlockKey {
		case "name":
			if joined != "" {
				name = joined
			}
		case "description":
			if joined != "" {
				description = joined
			}
		}
		activeBlockKey = ""
		blockParts = nil
	}

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		isIndented := strings.HasPrefix(rawLine, " ") || strings.HasPrefix(rawLine, "\t")
		if activeBlockKey != "" && isIndented {
			blockParts = append(blockParts, trimmed)
			continue
		}
		flushBlock()

		colonIdx := strings.IndexByte(rawLine, ':')
		if colonIdx <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(rawLine[:colonIdx]))
		val := strings.TrimSpace(rawLine[colonIdx+1:])
		if val == ">" || val == "|" || val == ">-" || val == "|-" || val == "" {
			if key == "name" || key == "description" {
				activeBlockKey = key
			}
			continue
		}
		unquoted := unquoteYAMLValue(val)
		switch key {
		case "name":
			name = collapseSingleLine(unquoted)
		case "description":
			description = collapseSingleLine(unquoted)
		}
	}
	flushBlock()
	return name, description
}

func unquoteYAMLValue(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

func collapseSingleLine(s string) string {
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}

func fallbackSkillName(cleanedPath string) string {
	base := path.Base(cleanedPath)
	if strings.EqualFold(base, "SKILL.md") {
		dir := path.Base(path.Dir(cleanedPath))
		if dir != "" && dir != "." && dir != "/" && dir != "procedural" && dir != "memories" {
			return dir
		}
	}
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" || stem == "." || stem == "/" {
		return "skill"
	}
	return stem
}
