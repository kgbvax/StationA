package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func writeSite(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	plain := []byte("console.log('main');")
	if err := os.WriteFile(filepath.Join(dir, "main.dart.js"), plain, 0o644); err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write(plain)
	zw.Close()
	if err := os.WriteFile(filepath.Join(dir, "main.dart.js.gz"), gz.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func serve(dir string, path, acceptEncoding string, hdr map[string]string) *httptest.ResponseRecorder {
	root := http.Dir(dir)
	h := revalidate(precompressed(root, http.FileServer(root)))
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if acceptEncoding != "" {
		req.Header.Set("Accept-Encoding", acceptEncoding)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPrecompressedServesGzip(t *testing.T) {
	dir := writeSite(t)
	rec := serve(dir, "/main.dart.js", "gzip, deflate, br", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding %q", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
		t.Fatalf("Content-Type %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control %q", got)
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(zr)
	if string(body) != "console.log('main');" {
		t.Fatalf("body %q", body)
	}
}

func TestPrecompressedRevalidates(t *testing.T) {
	dir := writeSite(t)
	first := serve(dir, "/main.dart.js", "gzip", nil)
	lm := first.Header().Get("Last-Modified")
	if lm == "" {
		t.Fatal("no Last-Modified")
	}
	rec := serve(dir, "/main.dart.js", "gzip", map[string]string{"If-Modified-Since": lm})
	if rec.Code != http.StatusNotModified {
		t.Fatalf("status %d, want 304", rec.Code)
	}
}

func TestPrecompressedFallsBack(t *testing.T) {
	dir := writeSite(t)
	for _, tc := range []struct{ path, enc string }{
		{"/main.dart.js", ""},
		{"/main.dart.js", "gzip;q=0, br"},
		{"/other.json", "gzip"},
		{"/", "gzip"},
	} {
		rec := serve(dir, tc.path, tc.enc, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %q: status %d", tc.path, tc.enc, rec.Code)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("%s %q: Content-Encoding %q", tc.path, tc.enc, got)
		}
	}
}

func TestAcceptsGzip(t *testing.T) {
	for in, want := range map[string]bool{
		"gzip": true, "GZIP": true, "br, gzip;q=0.5": true, "deflate": false,
		"": false, "gzip;q=0": false, "gzip; q=0.0": false,
	} {
		if got := acceptsGzip(in); got != want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", in, got, want)
		}
	}
}
