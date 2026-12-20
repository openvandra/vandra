package gates

import (
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os/exec"
	"path"
	"strconv"
	"strings"
)

// excluded is what may change without new acceptance: the repository
// root's documents and LICENSE, and the acceptance itself.
func excluded(p string) bool {
	if p == Path || p == SignaturePath || p == "LICENSE" {
		return true
	}
	return strings.HasSuffix(p, ".md") && !strings.Contains(p, "/")
}

// checkEmbeds refuses a tree whose code embeds a file the digest excludes:
// that file would reach a build unaccepted. Directives are read as the go
// command reads them, from each file's comments, indented or not.
func checkEmbeds(commit string, skipped []string) error {
	out, err := exec.Command("git", "grep", "-l", "-I", "-F", "-e", "go:embed", commit, "--", "*.go").Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return nil
	}
	if err != nil {
		return fmt.Errorf("git grep: %w", err)
	}
	for line := range strings.Lines(string(out)) {
		file, ok := strings.CutPrefix(strings.TrimSpace(line), commit+":")
		if !ok {
			return errors.New("invalid embed listing")
		}
		src, err := Git("show", commit+":"+file)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		for _, group := range f.Comments {
			for _, c := range group.List {
				rest, ok := strings.CutPrefix(c.Text, "//go:embed")
				if !ok || rest == "" || rest[0] != ' ' && rest[0] != '\t' {
					continue
				}
				patterns, err := embedPatterns(rest)
				if err != nil {
					return fmt.Errorf("%s: %w", file, err)
				}
				for _, pattern := range patterns {
					full := path.Join(path.Dir(file), strings.TrimPrefix(pattern, "all:"))
					for _, p := range skipped {
						if embeds(full, p) {
							return fmt.Errorf("%s embeds %s, which acceptance does not cover", file, p)
						}
					}
				}
			}
		}
	}
	return nil
}

// embeds reports whether pattern names p or one of the folders holding it.
func embeds(pattern, p string) bool {
	for ; p != "." && p != "/"; p = path.Dir(p) {
		if ok, err := path.Match(pattern, p); ok || err != nil {
			return true
		}
	}
	return false
}

func embedPatterns(s string) ([]string, error) {
	var out []string
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		if s[0] == '"' || s[0] == '`' {
			quoted, err := strconv.QuotedPrefix(s)
			if err != nil {
				return nil, err
			}
			p, err := strconv.Unquote(quoted)
			if err != nil {
				return nil, err
			}
			out, s = append(out, p), s[len(quoted):]
			continue
		}
		p, rest, _ := strings.Cut(s, " ")
		out, s = append(out, p), rest
	}
	return out, nil
}
