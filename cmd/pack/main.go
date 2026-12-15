// Build a single HTML file that opens from disk without a web server.
package main

import (
	"bytes"
	"compress/gzip"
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
	html := strings.NewReplacer(
		"__GO_LICENSE__", string(license),
		"__GO_RUNTIME__", string(glue),
		"__DEMO_WASM__", base64.StdEncoding.EncodeToString(buf.Bytes()),
	).Replace(page)
	return os.WriteFile(out, []byte(html), 0644)
}
