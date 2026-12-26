package main

// GET /v1/containers: Kennung → Name der laufenden Container, für „Serverauslastung“ im PDH
// (den Verbrauch liest das PDH selbst aus den cgroups, die Namen kennt nur Docker). Nur lesend.

import (
	"context"
	"net/http"
	"strings"
	"time"
)

func (a *updateAgent) containersHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	names := map[string]string{}
	err := a.logStream(ctx, func(line string) {
		id, name, ok := strings.Cut(line, "\t")
		if ok && len(id) >= 12 && len(names) < 200 {
			names[id[:12]] = name
		}
	}, "docker", "ps", "--no-trunc", "--format", "{{.ID}}\t{{.Names}}")
	if err != nil { // ohne Docker gibt es keine Namen
		writeMountJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "Docker nicht erreichbar"})
		return
	}
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": true, "containers": names})
}
