// Package project resolves the identity of the project a memory belongs to.
package project

import (
	"os"
	"path/filepath"
	"strings"
)

// Resolve returns the normalized name of the project rooted at dir.
//
// It prefers the repository name from the git origin remote and falls back to
// the base name of dir when dir is not a git repository or has no origin.
func Resolve(dir string) (string, error) {
	if origin, ok := gitOrigin(dir); ok {
		return Normalize(origin), nil
	}
	return Normalize(filepath.Base(dir)), nil
}

// Normalize turns a project name, path or remote URL into its canonical form:
// lowercased and trimmed, reduced to its last path segment, without a .git
// suffix, and with spaces replaced by dashes.
func Normalize(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.TrimRight(name, "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSuffix(name, ".git")
	return strings.ReplaceAll(name, " ", "-")
}

// gitOrigin returns the origin remote URL of the repository containing dir.
//
// The git config is parsed directly instead of running git: os/exec resolves
// the executable through PATH with faccessat2 on GOOS=linux, which Android's
// seccomp filter kills with SIGSYS, crashing the process before any fallback
// can run.
func gitOrigin(dir string) (string, bool) {
	gitDir, ok := findGitDir(dir)
	if !ok {
		return "", false
	}
	// Linked worktrees and submodules keep their shared config in the
	// common directory named by <gitdir>/commondir.
	configDir := gitDir
	if common := readCommonDir(filepath.Join(gitDir, "commondir")); common != "" {
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitDir, common)
		}
		configDir = filepath.Clean(common)
	}
	return originURL(filepath.Join(configDir, "config"))
}

// findGitDir walks up from dir to the filesystem root and returns the git
// directory of the first .git entry it finds. A .git directory is used as is;
// a .git file (worktrees, submodules) holds "gitdir: <path>".
func findGitDir(dir string) (string, bool) {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	} else {
		dir = filepath.Clean(dir)
	}
	for {
		entry := filepath.Join(dir, ".git")
		fi, err := os.Stat(entry)
		switch {
		case err == nil && fi.IsDir():
			return entry, true
		case err == nil:
			target, ok := readGitdirFile(entry)
			if !ok {
				return "", false
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(dir, target)
			}
			return filepath.Clean(target), true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// readGitdirFile reads a .git file and returns the path after "gitdir:".
func readGitdirFile(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(string(data))
	const prefix = "gitdir:"
	if len(line) < len(prefix) || !strings.EqualFold(line[:len(prefix)], prefix) {
		return "", false
	}
	target := strings.TrimSpace(line[len(prefix):])
	if target == "" {
		return "", false
	}
	return target, true
}

// readCommonDir reads a commondir file, which points from a linked worktree's
// git dir to the shared git dir. It returns "" when the file is absent.
func readCommonDir(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// originURL returns the url of [remote "origin"] from the git config at path.
func originURL(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return parseOriginURL(string(data))
}

// parseOriginURL extracts the first url of [remote "origin"] from git config
// text. Section headers are matched case-insensitively, values may be quoted
// and surrounding whitespace is ignored.
func parseOriginURL(config string) (string, bool) {
	var (
		section    string
		subsection string
		origin     string
		found      bool
	)
	for _, raw := range logicalLines(config) {
		line := strings.TrimSpace(raw)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			section, subsection = parseSectionHeader(line)
			continue
		}
		key, value := splitKeyValue(line)
		if found ||
			!strings.EqualFold(section, "remote") ||
			!strings.EqualFold(subsection, "origin") ||
			!strings.EqualFold(key, "url") {
			continue
		}
		if url := unquoteGitValue(value); url != "" {
			origin, found = url, true
		}
	}
	return origin, found
}

// logicalLines joins backslash-continued lines so each entry is one config
// statement.
func logicalLines(config string) []string {
	var (
		out []string
		cur strings.Builder
	)
	for _, raw := range strings.Split(config, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if strings.HasSuffix(line, `\`) && !strings.HasSuffix(line, `\\`) {
			cur.WriteString(strings.TrimSuffix(line, `\`))
			continue
		}
		cur.WriteString(line)
		out = append(out, cur.String())
		cur.Reset()
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// parseSectionHeader splits a "[section]" or "[section "subsection"]" header
// into its section name and subsection. The legacy "[section.subsection]"
// form is accepted too.
func parseSectionHeader(line string) (string, string) {
	line = strings.TrimPrefix(line, "[")
	if i := strings.IndexByte(line, ']'); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return "", ""
	}
	i := strings.IndexAny(line, " \t.")
	if i < 0 {
		return line, ""
	}
	section := line[:i]
	rest := strings.TrimSpace(line[i:])
	if strings.HasPrefix(rest, ".") {
		return section, strings.TrimSpace(rest[1:])
	}
	if strings.HasPrefix(rest, `"`) {
		rest = rest[1:]
		if j := strings.LastIndexByte(rest, '"'); j >= 0 {
			rest = rest[:j]
		}
		return section, rest
	}
	return section, rest
}

// splitKeyValue splits "key = value" into its trimmed parts. A bare key is a
// boolean and gets an empty value.
func splitKeyValue(line string) (string, string) {
	if i := strings.IndexByte(line, '='); i >= 0 {
		return strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+1:])
	}
	return strings.TrimSpace(line), ""
}

// unquoteGitValue decodes a git config value: a fully quoted value is
// unescaped, an unquoted one loses a trailing whitespace-delimited comment.
func unquoteGitValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if value[0] != '"' {
		if i := strings.IndexAny(value, "#;"); i > 0 && (value[i-1] == ' ' || value[i-1] == '\t') {
			value = strings.TrimSpace(value[:i])
		}
		return value
	}
	var b strings.Builder
	escaped := false
	for i := 1; i < len(value); i++ {
		c := value[i]
		if escaped {
			switch c {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			case '\\', '"':
				b.WriteByte(c)
			default:
				b.WriteByte('\\')
				b.WriteByte(c)
			}
			escaped = false
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '"':
			return b.String()
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}
