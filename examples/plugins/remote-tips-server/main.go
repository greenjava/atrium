// Command remote-tips-server is an example out-of-process Atrium plugin
// sidecar. It implements the Atrium HTTP plugin invocation contract.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

type invocation struct {
	Kind   string `json:"kind"`
	Plugin string `json:"plugin"`
	Action string `json:"action"`
	Event  string `json:"event"`
	Locale string `json:"locale"`
	User   struct {
		ID          string `json:"id"`
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		OrgID       string `json:"org_id"`
		Role        string `json:"role"`
	} `json:"user"`
	Request struct {
		Method string            `json:"method"`
		Path   string            `json:"path"`
		Query  map[string]string `json:"query"`
	} `json:"request"`
	Payload struct {
		OrgID      string         `json:"org_id"`
		ActorID    string         `json:"actor_id"`
		TargetType string         `json:"target_type"`
		TargetID   string         `json:"target_id"`
		Data       map[string]any `json:"data"`
	} `json:"payload"`
	Config map[string]any `json:"config"`
}

func main() {
	addr := strings.TrimSpace(os.Getenv("ATRIUM_REMOTE_TIPS_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:18099"
	}
	token := os.Getenv("REMOTE_TIPS_TOKEN")
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/invoke", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var in invocation
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
		if err := decoder.Decode(&in); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if in.Kind == "event" {
			log.Println("remote-tips-server: event received")
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if in.Kind != "action" {
			http.Error(w, "unsupported invocation kind", http.StatusBadRequest)
			return
		}
		switch in.Action {
		case "ping":
			writeJSON(w, map[string]any{
				"plugin": "remote-tips", "runtime": "http", "action": "ping",
				"locale": in.Locale, "user": in.User.ID, "query": in.Request.Query,
				"config": in.Config,
			})
		case "dashboard":
			writeJSON(w, dashboardWidget(in.Locale))
		default:
			http.Error(w, "unknown action", http.StatusNotFound)
		}
	})
	server := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	log.Println("remote-tips-server listening for /invoke and /healthz")
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func dashboardWidget(locale string) map[string]any {
	text := "This dashboard widget is served by an out-of-process plugin sidecar."
	items := []string{"Run the sidecar on 127.0.0.1:18099", "Point endpoint at /invoke", "Add auth_token_env for shared-secret auth"}
	linkLabel := "Open courses"
	if strings.HasPrefix(strings.ToLower(locale), "fr") {
		text = "Ce widget est servi par un plugin hors processus."
		items = []string{"Lancez le sidecar sur 127.0.0.1:18099", "Pointez endpoint vers /invoke", "Ajoutez auth_token_env pour un secret partagé"}
		linkLabel = "Ouvrir les cours"
	}
	return map[string]any{
		"kind": "atrium.widget", "version": 1, "title": "Remote plugin",
		"elements": []map[string]any{
			{"type": "text", "text": text},
			{"type": "badge", "label": "Out-of-process", "tone": "success"},
			{"type": "list", "items": items},
			{"type": "link", "label": linkLabel, "href": "/"},
		},
	}
}

func writeJSON(w http.ResponseWriter, value any) {
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("encode response: %v", err)
	}
}
