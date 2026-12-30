package main

import (
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/web"
)

// TestOfflinePreview follows internal links against the isolated preview mux.
// Optional export contains fixtures only, with no API credentials or network dependency.
func TestOfflinePreview(t *testing.T) {
	if err := templates(false); err != nil {
		t.Fatal(err)
	}
	mux := previewRouter()
	pages := map[string]string{}
	queue := []string{"/dashboard", "/dashboard?days=7", "/dashboard?days=30", "/integrations?sample=on"}
	for _, id := range []string{"101", "102", "103", "104"} {
		queue = append(queue, "/services?repo="+id, "/services/new?repo="+id, "/services?archived=1&repo="+id, "/rollbacks?repo="+id, "/deployments?repo="+id)
	}
	links := regexp.MustCompile(`(?:href|hx-get)="(/[^"]+)"`)
	read := func(path string) string {
		v, err := web.StaticFS.ReadFile("static/" + path)
		if err != nil {
			t.Fatal(err)
		}
		return string(v)
	}
	icon := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(read("favicon.svg")))
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		if _, ok := pages[path]; ok || strings.HasPrefix(path, "/static/") || strings.Contains(path, "kit.zip") || strings.Contains(path, "download=") {
			continue
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		if strings.HasPrefix(path, "/deployments") || path == "/integrations?sample=on" {
			req.AddCookie(&http.Cookie{Name: auth.PreviewCloudCookie, Value: "on"})
		}
		mux.ServeHTTP(w, req)
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, "ZgotmplZ") || strings.Contains(body, "dev-preview-token") || strings.Contains(body, "<!DOCTYPE") && !strings.Contains(body, "</html>") {
			t.Fatalf("preview %s status %d, unsafe or incomplete output", path, w.Code)
		}
		if path == "/dashboard" && !strings.Contains(body, "chart-column") {
			t.Fatal("missing activity chart")
		}
		if (strings.HasPrefix(path, "/deployments") || strings.HasPrefix(path, "/integrations")) && strings.Contains(body, `<script defer src="https://`) {
			t.Fatal("deployment credential form must use first-party scripts only")
		}
		if _, tail, ok := strings.Cut(body, "<body "); ok {
			_, body, _ = strings.Cut(tail, ">")
			body, _, _ = strings.Cut(body, "</body>")
		}
		pages[path] = strings.ReplaceAll(body, "/static/favicon.svg", icon)
		for _, m := range links.FindAllStringSubmatch(body, -1) {
			queue = append(queue, html.UnescapeString(m[1]))
		}
		if len(pages) > 250 {
			t.Fatal("unexpected preview link cycle")
		}
	}
	if out := os.Getenv("LAUNCHPAD_PREVIEW_FILE"); out != "" {
		zip := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/deployments/kit.zip", nil)
		req.AddCookie(&http.Cookie{Name: auth.PreviewCloudCookie, Value: "on"})
		mux.ServeHTTP(zip, req)
		if zip.Code != 200 || !strings.HasPrefix(zip.Body.String(), "PK") {
			t.Fatal("missing workflow kit")
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(out), "cloudflare-kit.zip"), zip.Body.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
		bundle, _ := json.Marshal(pages)
		script, err := os.ReadFile("preview.js")
		if err != nil {
			t.Fatal(err)
		}
		data := `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Launchpad · Interactive preview</title><style>` + read("css/app.css") + `</style><body><div id="preview"></div><script>const pages=` + string(bundle) + ";\n" + string(script) + "\n" + read("js/app.js") + "\n</script></body></html>"
		if err = os.WriteFile(out, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
}
