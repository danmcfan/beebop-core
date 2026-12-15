package main

import (
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"strings"
	"testing"
)

func TestStandalonePage(t *testing.T) {
	html := assemble("const init = true;\r\n", "Go test license", []byte{0, 1, 2, 3})
	if marker := regexp.MustCompile(`__[A-Z_]+__`).FindString(html); marker != "" {
		t.Fatalf("unresolved placeholder %s", marker)
	}
	for _, want := range []string{
		"Go test license", "SIL OPEN FONT LICENSE", "data:image/webp;base64,", "AAECAw==", "connect-src 'none'", "'wasm-unsafe-eval'",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Count(html, "data:font/woff2;base64,") != 2 {
		t.Error("expected two embedded fonts")
	}
	if regexp.MustCompile(`(?i)<(?:script|link|img)\b[^>]*(?:src|href)=["']https?:`).MatchString(html) {
		t.Error("demo requires an external resource")
	}
	// An extra newline or a CRLF in the script breaks the browser's CSP check.
	scripts := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindAllStringSubmatch(html, -1)
	if len(scripts) != 1 {
		t.Fatalf("got %d scripts, want one", len(scripts))
	}
	script := strings.ReplaceAll(scripts[0][1], "\r\n", "\n")
	sum := sha256.Sum256([]byte(script))
	if !strings.Contains(html, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") {
		t.Error("embedded script does not match the content security policy")
	}
}
