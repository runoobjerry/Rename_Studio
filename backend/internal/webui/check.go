// Package webui provides embedded WebUI assets for release builds and
// verifies that a built frontend/dist tree is complete before serving.
package webui

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// ValidateBuild verifies that fsys contains index.html and every local script
// or stylesheet referenced by it.
func ValidateBuild(fsys fs.FS) error {
	if fsys == nil {
		return errors.New("WebUI filesystem is nil")
	}
	raw, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return fmt.Errorf("WebUI build is incomplete (missing index.html): %w", err)
	}
	for _, ref := range extractReferences(string(raw)) {
		parsed, err := url.Parse(ref)
		if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.Path == "" {
			continue
		}
		unescaped, err := url.PathUnescape(parsed.Path)
		if err != nil {
			return fmt.Errorf("WebUI build has invalid asset path %q", ref)
		}
		trimmed := strings.TrimPrefix(unescaped, "/")
		if trimmed == "" {
			continue
		}
		cleaned := path.Clean(trimmed)
		if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.ContainsRune(cleaned, '\\') {
			return fmt.Errorf("WebUI build references out-of-root asset %q", ref)
		}
		info, err := fs.Stat(fsys, cleaned)
		if err != nil || info.IsDir() {
			return fmt.Errorf("WebUI build is incomplete: %s", ref)
		}
	}
	return nil
}

var (
	htmlCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlTagRe     = regexp.MustCompile(`(?is)<(script|link)\b([^>]*)>`)
	htmlAttrRe    = regexp.MustCompile(`(?i)\b([a-z][a-z0-9_-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
)

func extractReferences(html string) []string {
	cleaned := htmlCommentRe.ReplaceAllString(html, "")
	var refs []string
	for _, tagMatch := range htmlTagRe.FindAllStringSubmatch(cleaned, -1) {
		wantAttr := "src"
		if strings.EqualFold(tagMatch[1], "link") {
			wantAttr = "href"
		}
		for _, attrMatch := range htmlAttrRe.FindAllStringSubmatch(tagMatch[2], -1) {
			if !strings.EqualFold(attrMatch[1], wantAttr) {
				continue
			}
			val := attrMatch[2]
			if val == "" {
				val = attrMatch[3]
			}
			if val == "" {
				val = attrMatch[4]
			}
			if val != "" {
				refs = append(refs, val)
			}
		}
	}
	return refs
}
