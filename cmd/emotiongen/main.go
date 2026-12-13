// Command emotiongen regenerates the browser emotion table in
// internal/server/static/js/utils.js from the canonical Go spec in
// internal/vrmanim/emotion.go. Run from the repo root after editing specs:
//
//	go run ./cmd/emotiongen
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/user/mai/internal/vrmanim"
)

const (
	beginMarker = "// === BEGIN GENERATED EMOTION_SPEC (source: internal/vrmanim/emotion.go; regenerate: go run ./cmd/emotiongen) ==="
	endMarker   = "// === END GENERATED EMOTION_SPEC ==="
)

func main() {
	path := filepath.Join("internal", "server", "static", "js", "utils.js")
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "emotiongen:", err)
		os.Exit(1)
	}
	src := string(data)
	bi := strings.Index(src, beginMarker)
	ei := strings.Index(src, endMarker)
	if bi < 0 || ei < 0 || ei < bi {
		fmt.Fprintln(os.Stderr, "emotiongen: GENERATED markers not found in utils.js")
		os.Exit(1)
	}
	block := beginMarker + "\n" + vrmanim.GenerateEmotionSpecJS() + "\n" + endMarker
	out := src[:bi] + block + src[ei+len(endMarker):]
	if out == src {
		fmt.Println("emotiongen: utils.js already in sync")
		return
	}
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "emotiongen:", err)
		os.Exit(1)
	}
	fmt.Println("emotiongen: regenerated emotion spec in utils.js")
}
