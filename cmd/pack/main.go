// Build a single HTML file that works both from disk and on a static host.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

//go:embed page.html
var page string

//go:embed app.css
var styles string

//go:embed app.js
var app string

//go:embed assets/sietch.webp
var banner []byte

//go:embed assets/jost.woff2
var displayFont []byte

//go:embed assets/dm-sans.woff2
var textFont []byte

//go:embed assets/jost-OFL.txt
var displayLicense string

//go:embed assets/dm-sans-OFL.txt
var textLicense string

func main() {
	out := flag.String("o", "beebop.html", "destination HTML file")
	flag.Parse()
	if err := pack(*out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func pack(out string) error {
	dir, err := os.MkdirTemp("", "beebop-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "demo.wasm")
	build := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -buildid=", "-o", path, "./cmd/web")
	build.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0", "GOPROXY=off")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		return err
	}
	wasm, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	zip := gzip.NewWriter(&buf)
	if _, err := zip.Write(wasm); err != nil {
		return err
	}
	if err := zip.Close(); err != nil {
		return err
	}

	root := runtime.GOROOT()
	glue, err := os.ReadFile(filepath.Join(root, "lib", "wasm", "wasm_exec.js"))
	if err != nil {
		return err
	}
	license, err := os.ReadFile(filepath.Join(root, "LICENSE"))
	if os.IsNotExist(err) {
		// Some package managers install the license beside libexec.
		license, err = os.ReadFile(filepath.Join(root, "..", "LICENSE"))
	}
	if err != nil {
		return err
	}
	html := assemble(string(glue), string(license), buf.Bytes())
	if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
		return err
	}
	return os.WriteFile(out, []byte(html), 0644)
}

func assemble(glue, license string, zipped []byte) string {
	encode := base64.StdEncoding.EncodeToString
	css := strings.NewReplacer(
		"__SIETCH__", encode(banner),
		"__JOST__", encode(displayFont),
		"__DM_SANS__", encode(textFont),
	).Replace(styles)
	// Hash exactly the bytes the browser sees, even on a CRLF checkout.
	script := glue + "\n;\n" + strings.ReplaceAll(app, "__DEMO_WASM__", encode(zipped))
	script = strings.ReplaceAll(script, "\r\n", "\n")
	sum := sha256.Sum256([]byte(script))
	return strings.NewReplacer(
		"__LICENSES__", license+"\n"+displayLicense+"\n"+textLicense,
		"__STYLES__", css,
		"__SCRIPT__", script,
		"__HASH__", encode(sum[:]),
	).Replace(page)
}
