package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	unusedPropertyRe = regexp.MustCompile(`property:\s*"([A-Za-z0-9_]+)"`)
	unusedFieldRe    = regexp.MustCompile(`field:\s*"\.[^"]+\.([a-z0-9_]+)"`)
	typeImportRe     = regexp.MustCompile(`(?m)^[ \t]*import\s+type\s+[^;]+?\s+from\s+["'][^"']+["'];`)
	importPathRe     = regexp.MustCompile(`from\s+["'](\.[^"']+)["']`)
)

// TestNshUnusedReadsStayUnused enforces the write-guard allowlist: if nsh,
// packages/app, or any apps/web module imported by nsh starts reading a field
// listed in UNUSED_READS, this test fails so the field is removed from the
// allowlist before shipping.
func TestNshUnusedReadsStayUnused(t *testing.T) {
	root := filepath.Clean(filepath.Join("..", ".."))
	guardPath := filepath.Join(root, "apps", "nsh", "src", "client", "write-guard.ts")
	guardBytes, err := os.ReadFile(guardPath)
	if err != nil {
		t.Fatalf("read write-guard.ts: %v", err)
	}
	props := uniqueMatches(unusedPropertyRe, string(guardBytes))
	fields := uniqueMatches(unusedFieldRe, string(guardBytes))
	if len(props) == 0 || len(fields) == 0 {
		t.Fatalf("expected non-empty UNUSED_READS in %s", guardPath)
	}

	files := collectNshScannedFiles(t, root)
	if len(files) == 0 {
		t.Fatal("no source files collected for UNUSED_READS scan")
	}

	tokens := append(props, fields...)
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if hit := findForbiddenToken(string(data), tokens); hit != "" {
			rel, _ := filepath.Rel(root, path)
			t.Errorf("%s references UNUSED_READS field %q; remove it from UNUSED_READS in write-guard.ts", rel, hit)
		}
	}

	// Self-check: a file reading a listed property must be caught.
	if hit := findForbiddenToken("const x = update.lastFailure;", tokens); hit != "lastFailure" {
		t.Fatalf("scanner failed self-check: got %q, want lastFailure", hit)
	}
}

func uniqueMatches(re *regexp.Regexp, src string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		if len(m) > 1 && !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

func collectNshScannedFiles(t *testing.T, root string) []string {
	t.Helper()
	seen := map[string]bool{}
	var queue []string
	add := func(p string) {
		p = filepath.Clean(p)
		base := filepath.Base(p)
		if seen[p] || strings.Contains(base, ".test.") || base == "write-guard.ts" || base == "interface.ts" {
			return
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return
		}
		seen[p] = true
		queue = append(queue, p)
	}

	// 1. All production files in apps/nsh/src (excluding tests, write-guard.ts, interface.ts).
	nshSrc := filepath.Join(root, "apps", "nsh", "src")
	if err := filepath.WalkDir(nshSrc, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		base := d.Name()
		if !strings.HasSuffix(base, ".ts") && !strings.HasSuffix(base, ".tsx") {
			return nil
		}
		if strings.Contains(base, ".test.") || base == "write-guard.ts" || base == "interface.ts" {
			return nil
		}
		add(p)
		return nil
	}); err != nil {
		t.Fatalf("walk apps/nsh/src: %v", err)
	}

	// 2. Follow relative imports transitively (catches all apps/web/src files used by nsh).
	for i := 0; i < len(queue); i++ {
		data, err := os.ReadFile(queue[i])
		if err != nil {
			continue
		}
		dir := filepath.Dir(queue[i])
		// Type-only references to web components bring no senders or reads into nsh.
		src := typeImportRe.ReplaceAllString(string(data), "")
		for _, m := range importPathRe.FindAllStringSubmatch(src, -1) {
			if len(m) < 2 {
				continue
			}
			add(resolveNshImport(filepath.Join(dir, m[1])))
		}
	}

	// 3. Hand-written packages/app/src files (excluding generated protos and tests).
	// Note: packages/app/src/update.ts writes retrySha256 (an input field), never reads
	// Update's lastFailure/availableRefused/availableSha256.
	appSrc := filepath.Join(root, "packages", "app", "src")
	if err := filepath.WalkDir(appSrc, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "gen" {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		base := d.Name()
		if (!strings.HasSuffix(base, ".ts") && !strings.HasSuffix(base, ".tsx")) || strings.Contains(base, ".test.") {
			return nil
		}
		add(p)
		return nil
	}); err != nil {
		t.Fatalf("walk packages/app/src: %v", err)
	}

	return queue
}

func resolveNshImport(path string) string {
	if filepath.Ext(path) == "" {
		for _, base := range []string{path, filepath.Join(path, "index")} {
			for _, ext := range []string{".ts", ".tsx"} {
				if info, err := os.Stat(base + ext); err == nil && !info.IsDir() {
					return base + ext
				}
			}
		}
	}
	return path
}

func findForbiddenToken(src string, tokens []string) string {
	for _, tok := range tokens {
		re := regexp.MustCompile(`\b` + regexp.QuoteMeta(tok) + `\b`)
		if re.FindStringIndex(src) != nil {
			return tok
		}
	}
	return ""
}

func TestNshScansRuntimeImports(t *testing.T) {
	src := `import type {
  Button,
} from "./web-only.tsx";
import { type Row, open } from "./screen.ts";
export { load } from "./data.ts";`
	imports := uniqueMatches(importPathRe, typeImportRe.ReplaceAllString(src, ""))
	if got := strings.Join(imports, ","); got != "./screen.ts,./data.ts" {
		t.Fatalf("runtime imports: %s", got)
	}
}

func TestNshScansExtensionlessImports(t *testing.T) {
	root := t.TempDir()
	for path, src := range map[string]string{
		"apps/nsh/src/main.ts":      `import { screen } from "../../web/src/screen";`,
		"apps/web/src/screen.tsx":   `export { screen } from "./model";`,
		"apps/web/src/model.ts":     `export const screen = update.lastFailure;`,
		"packages/app/src/empty.ts": "",
	} {
		file := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range collectNshScannedFiles(t, root) {
		if file == filepath.Join(root, "apps/web/src/model.ts") {
			return
		}
	}
	t.Fatal("missed a field read behind extensionless .tsx and .ts imports")
}
