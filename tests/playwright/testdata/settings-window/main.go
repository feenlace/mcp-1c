package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"sync"

	"github.com/feenlace/mcp-1c/configureui"
)

//go:embed window.html preference.js preference.css
var files embed.FS

func main() {
	page := template.Must(configureui.Parse(files, "window.html"))
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	const token = "settings-test"
	var mu sync.Mutex
	view := struct {
		configureui.Page
		ProductVersion string
		KeepDraft      bool
	}{
		Page:           configureui.Page{Edition: "Локальные предпочтения", Theme: "light", CSRF: token},
		ProductVersion: "fixture-7",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := page.Execute(w, view); err != nil {
			log.Print(err)
		}
	})
	for path, contentType := range map[string]string{
		"ui.css":         "text/css",
		"ui.js":          "text/javascript",
		"preference.css": "text/css",
		"preference.js":  "text/javascript",
	} {
		mux.HandleFunc("GET /"+path, func(w http.ResponseWriter, r *http.Request) {
			data, found := configureui.Asset(path)
			if !found {
				data, _ = files.ReadFile(path)
			}
			w.Header().Set("Content-Type", contentType+"; charset=utf-8")
			_, _ = w.Write(data)
		})
	}
	mux.HandleFunc("POST /{action}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-CSRF-Token") != token || r.Header.Get("Origin") != "http://"+listener.Addr().String() {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.PathValue("action") {
		case "theme":
			view.Theme = r.FormValue("theme")
			_ = json.NewEncoder(w).Encode(map[string]string{"Theme": view.Theme})
		case "preference":
			view.KeepDraft = r.FormValue("draft") == "true"
			_, _ = w.Write([]byte("{}"))
		default:
			http.NotFound(w, r)
		}
	})
	fmt.Printf("http://%s/\n", listener.Addr())
	log.Fatal(http.Serve(listener, mux))
}
