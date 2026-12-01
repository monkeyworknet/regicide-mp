package server

// buildStamp names one build of the client. It is a hash of the shell and every script and stylesheet,
// so any change to the client produces a new name — and a new name is a new URL, which no cache can
// answer from the wrong build.
//
// This exists because a CDN rewrote our Cache-Control (no-cache -> max-age=14400 for .js on Cloudflare's
// Browser Cache TTL). The shell is always fresh, so the only durable guarantee is that a fresh shell
// asks for fresh asset URLs.

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"sort"
	"strings"
)

func buildStamp(files fs.FS) string {
	names := make([]string, 0, 32)
	_ = fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".css") || p == "index.html" {
			names = append(names, p)
		}
		return nil
	})
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		raw, err := fs.ReadFile(files, name)
		if err != nil {
			continue
		}
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write(raw)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}
