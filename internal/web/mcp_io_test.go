package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

// KI-Zugang (MCP, 0.82.94): Werkzeuge für Import und Export ohne Datenbank.

var mcpIONames = []string{"io_connections", "io_connection_info", "io_mappings", "io_source_values", "io_export_sources",
	"io_asset_tree", "io_suggest_mappings", "calc_values", "calc_inputs", "io_mappings_create"}

func TestMCPIORegistered(t *testing.T) {
	for _, n := range mcpIONames {
		tl, ok := mcpLookup(n)
		if !ok {
			t.Errorf("%s fehlt", n)
			continue
		}
		if tl.Needs == nil {
			t.Errorf("%s ohne Fachrecht", n)
		}
		if n == "io_mappings_create" {
			if !tl.Write || tl.ReadOnly || tl.Destructive || tl.rateClass() != mcpRateWrite || !tl.audited() {
				t.Errorf("io_mappings_create: %+v", tl)
			}
			continue
		}
		if !tl.ReadOnly || tl.Write || tl.rateClass() != mcpRateRead {
			t.Errorf("%s soll nur lesen: %+v", n, tl)
		}
	}
	// Übernehmen, Löschen, Prüfen, Ausführen und Vorschläge des Copilot gibt es über MCP nicht.
	for _, n := range mcpToolNames() {
		if strings.HasPrefix(n, "io_") && (strings.Contains(n, "delete") || strings.Contains(n, "apply") || strings.Contains(n, "run") || strings.Contains(n, "check")) {
			t.Errorf("Werkzeug %s darf es nicht geben", n)
		}
	}
}

func TestMCPIOVisibility(t *testing.T) {
	read := mcpToken{ID: "io-r", Scope: mcpScopeRead}
	write := mcpToken{ID: "io-w", Scope: mcpScopeWrite}
	cases := []struct {
		name  string
		perms []string
		tok   mcpToken
		see   []string
		hide  []string
	}{
		{"nur import.read", []string{"import.read"}, write,
			[]string{"io_connections", "io_connection_info", "io_mappings", "io_source_values", "io_asset_tree", "calc_values", "calc_inputs"},
			[]string{"io_export_sources", "io_suggest_mappings", "io_mappings_create"}},
		{"nur export.read", []string{"export.read"}, write,
			[]string{"io_connections", "io_mappings", "io_asset_tree"},
			[]string{"io_source_values", "io_export_sources", "calc_values", "io_suggest_mappings"}},
		{"export.read und import.read", []string{"export.read", "import.read"}, read,
			[]string{"io_export_sources"}, []string{"io_mappings_create"}},
		{"schreiben ohne mcp.write", []string{"import.read", "import.write"}, write,
			[]string{"io_suggest_mappings"}, []string{"io_mappings_create"}},
		{"schreiben mit Nur-lesen-Schlüssel", []string{"import.read", "import.write", permMCPWrite}, read,
			[]string{"io_suggest_mappings"}, []string{"io_mappings_create"}},
		{"schreiben", []string{"import.read", "import.write", permMCPWrite}, write,
			[]string{"io_mappings_create", "io_suggest_mappings"}, nil},
		{"keine Rechte", nil, write, nil, mcpIONames},
	}
	for _, c := range cases {
		h := &Handler{hasPermHook: mcpPermHook(c.perms...)}
		l := mcpListNames(h, c.tok)
		for _, n := range c.see {
			if l[n] == nil {
				t.Errorf("%s: %s fehlt", c.name, n)
			}
		}
		for _, n := range c.hide {
			if l[n] != nil {
				t.Errorf("%s: %s sichtbar", c.name, n)
			}
		}
	}
	if sch := mcpListNames(&Handler{hasPermHook: mcpPermHook("import.write", permMCPWrite)}, write)["io_mappings_create"]["inputSchema"].(map[string]any); sch["properties"].(map[string]any)["request_id"] == nil {
		t.Errorf("io_mappings_create ohne request_id: %v", sch)
	}
}

func TestMCPIONote(t *testing.T) {
	if got := mcpIONote("", "", "pdhmcp_ab"); got != "über KI-Zugang (Schlüssel pdhmcp_ab)" {
		t.Errorf("leer: %q", got)
	}
	if got := mcpIONote("Vorlauf", "°C", "pdhmcp_ab"); got != "Vorlauf · Einheit °C · über KI-Zugang (Schlüssel pdhmcp_ab)" {
		t.Errorf("Einheit: %q", got)
	}
	if got := mcpIONote("Einheit °C", "°C", ""); got != "Einheit °C · über KI-Zugang" {
		t.Errorf("Einheit doppelt: %q", got)
	}
	long := mcpIONote(strings.Repeat("ä", 600), "kW", "pdhmcp_ab")
	if n := len([]rune(long)); n > mcpIONoteMax || !strings.HasSuffix(long, "über KI-Zugang (Schlüssel pdhmcp_ab)") {
		t.Errorf("gekürzt: %d Zeichen, %q", n, long[len(long)-60:])
	}
	in := importMappingCreateInput{SourceRef: "a", InfrastructureID: "x", Name: "Wert", Note: long}
	if err := in.normalize(); err != nil {
		t.Errorf("Notiz zu lang für die Zuordnung: %v", err)
	}
}

func TestMCPIORedact(t *testing.T) {
	cfg := map[string]string{"password": "Geheim-Kennwort-42", "host": "10.1.2.3"}
	out, err := mcpIORedact(cfg, `{"host":"10.1.2.3","x":"Geheim-Kennwort-42"}`, nil)
	if err != nil || strings.Contains(out, "Geheim-Kennwort-42") || !strings.Contains(out, "10.1.2.3") {
		t.Errorf("Ausgabe: %q %v", out, err)
	}
	_, err = mcpIORedact(cfg, "", errors.New("login failed for Geheim-Kennwort-42"))
	if err == nil || strings.Contains(err.Error(), "Geheim-Kennwort-42") {
		t.Errorf("Fehler: %v", err)
	}
}

func TestMCPIOLiveGate(t *testing.T) {
	h := &Handler{}
	r := httptest.NewRequest("POST", "/mcp", nil)
	tok := mcpToken{ID: "io-live-" + t.Name(), Prefix: "pdhmcp_live"}
	r = r.WithContext(context.WithValue(r.Context(), mcpCtxToken, tok))

	if _, err := h.mcpIOLive(r, &copilotConn{ID: "c1"}); err == nil || !strings.Contains(err.Error(), "Import ausführen") {
		t.Errorf("ohne Recht: %v", err)
	}
	c := &copilotConn{ID: "c-live-1", CanExecute: true}
	release, err := h.mcpIOLive(r, c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.mcpIOLive(r, c); err == nil || !strings.Contains(err.Error(), "gerade schon") {
		t.Errorf("zweites gleichzeitiges Lesen: %v", err)
	}
	release()
	n := 2 // zwei Aufrufe oben zählen schon
	for ; n < mcpIOLivePerMinute; n++ {
		rel, err := h.mcpIOLive(r, &copilotConn{ID: "c-live-2", CanWrite: true})
		if err != nil {
			t.Fatalf("Aufruf %d: %v", n+1, err)
		}
		rel()
	}
	if _, err := h.mcpIOLive(r, &copilotConn{ID: "c-live-3", CanWrite: true}); err == nil || !strings.Contains(err.Error(), "je Minute") {
		t.Errorf("Grenze: %v", err)
	}

	h.mlock.locked = true
	if _, err := h.mcpIOLive(r, &copilotConn{ID: "c-live-4", CanWrite: true}); err == nil || !strings.Contains(err.Error(), "Wartung") {
		t.Errorf("Wartung: %v", err)
	}
}

func TestMCPIOConnRejectsBadID(t *testing.T) {
	h := &Handler{hasPermHook: mcpPermHook("import.read")}
	r := httptest.NewRequest("POST", "/mcp", nil)
	for _, id := range []string{"", "abc", "x00000000-0000-0000-0000-000000000000", "00000000-0000-0000-0000-000000000000;"} {
		if _, err := h.mcpIOConn(r, id); err == nil || !strings.Contains(err.Error(), "io_connections") {
			t.Errorf("%q: %v", id, err)
		}
	}
	if _, err := h.buildCopilotConn(context.Background(), r, "import", "x00000000-0000-0000-0000-000000000000"); !errors.Is(err, errCopilotConnBad) {
		t.Errorf("Builder: %v", err)
	}
	if _, err := h.buildCopilotConn(context.Background(), r, "sync", "00000000-0000-0000-0000-000000000000"); !errors.Is(err, errCopilotConnBad) {
		t.Errorf("Richtung: %v", err)
	}
}

// Codex Runde 1 (Teil b, 3): Beginnt die Wartung mitten im Stapel, legt
// io_mappings_create keine weitere Zeile an und nennt angelegte und offene Zeilen.
func TestMCPIOEachRowStopsAtMaintenance(t *testing.T) {
	h := &Handler{}
	res := bulkResult{Errors: []bulkError{}}
	index := []int{0, 2, 3, 5} // Zeile 1 und 4 schon vorher abgelehnt
	var called []int
	run := h.mcpIOEachRow(&res, index, func(j int) bulkResult {
		called = append(called, j)
		switch j {
		case 0:
			return bulkResult{Created: 1}
		case 1:
			// nach dieser Zeile beginnt die Wartung
			h.mlock.mu.Lock()
			h.mlock.locked = true
			h.mlock.mu.Unlock()
			return bulkResult{Errors: []bulkError{{Index: 0, Error: "abgelehnt"}}}
		}
		t.Fatalf("Zeile %d nach Beginn der Wartung angelegt", j)
		return bulkResult{}
	})
	if !run.Aborted || len(called) != 2 {
		t.Fatalf("Abbruch fehlt: %+v, aufgerufen %v", run, called)
	}
	if res.Created != 1 || len(run.Created) != 1 || run.Created[0] != 0 {
		t.Errorf("angelegt: %+v %+v", res, run)
	}
	if len(run.Pending) != 2 || run.Pending[0] != 3 || run.Pending[1] != 5 {
		t.Errorf("nicht bearbeitet: %v", run.Pending)
	}
	if len(res.Errors) != 1 || res.Errors[0].Index != 2 {
		t.Errorf("Fehler mit Eingabezeile: %+v", res.Errors)
	}

	// ohne Wartung: alle Zeilen, kein Abbruch
	h2 := &Handler{}
	res2 := bulkResult{Errors: []bulkError{}}
	run2 := h2.mcpIOEachRow(&res2, []int{0, 1}, func(int) bulkResult { return bulkResult{Skipped: 1} })
	if run2.Aborted || res2.Skipped != 2 || len(run2.Pending) != 0 {
		t.Errorf("ohne Wartung: %+v %+v", run2, res2)
	}
}

// Codex Runde 2 (B1): geschwärzt wird vor der JSON-Kodierung – auch Geheimnisse mit
// Anführungszeichen, Backslash und Zeilenumbruch, als Schlüssel und an der Kürzungsgrenze.
func TestMCPIOOutRedactsBeforeEncoding(t *testing.T) {
	secret := "Ge\"he\\im\nKenn<wort>&42"
	cfg := map[string]string{"password": secret, "host": "10.1.2.3"}
	type row struct {
		Beispiel string `json:"beispiel"`
	}
	v := map[string]any{
		"zeilen":  []row{{"vorher " + secret + " nachher"}},
		"hinweis": map[string]any{secret: "Schlüssel", "host": "10.1.2.3", "zahl": 12345678901234567},
	}
	out, err := mcpIOOut(cfg, v)
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := json.Marshal(secret)
	for _, bad := range []string{secret, string(enc[1 : len(enc)-1]), "Kenn", `he\\im`} {
		if strings.Contains(out, bad) {
			t.Errorf("Geheimnis %q in der Antwort: %s", bad, out)
		}
	}
	if !strings.Contains(out, "10.1.2.3") || !strings.Contains(out, "12345678901234567") || !strings.Contains(out, redacted) {
		t.Errorf("Antwort verändert: %s", out)
	}
	// Geheimnis genau an der Kürzungsgrenze von jsonOut: kein Teil davon darf bleiben.
	long := "Abcdef-Geheim-0123456789"
	pad := strings.Repeat("x", 24000-len(`{"t":"`)-10)
	out, err = mcpIOOut(map[string]string{"bearer_token": long}, map[string]any{"t": pad + long})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, long[:10]) {
		t.Errorf("Teil des Geheimnisses an der Kürzungsgrenze: …%s", out[len(out)-60:])
	}
}

// Codex Runde 3 (B1): IDs aus den Argumenten der KI in Kleinbuchstaben wie id::text.
func TestMCPIOIDLower(t *testing.T) {
	up := " 0190ABCD-EF01-7A2B-8C3D-4E5F6A7B8C9D "
	if got := mcpIOID(up); got != "0190abcd-ef01-7a2b-8c3d-4e5f6a7b8c9d" {
		t.Errorf("mcpIOID(%q) = %q", up, got)
	}
	if got := mcpIOID("Keine-ID"); got != "Keine-ID" {
		t.Errorf("keine ID verändert: %q", got)
	}
	rows, err := proposalRowsFromInput(map[string]any{"rows": []any{map[string]any{"op": "ADD",
		"import_mapping_id": "0190ABCD-EF01-7A2B-8C3D-4E5F6A7B8C9D", "mapping_id": "0190ABCD-EF01-7A2B-8C3D-4E5F6A7B8C9E",
		"infrastructure_id": "0190ABCD-EF01-7A2B-8C3D-4E5F6A7B8C9F"}}})
	if err != nil || len(rows) != 1 || rows[0].ImportMappingID != strings.ToLower(rows[0].ImportMappingID) ||
		rows[0].MappingID != strings.ToLower(rows[0].MappingID) || rows[0].InfrastructureID != strings.ToLower(rows[0].InfrastructureID) {
		t.Errorf("Vorschlag mit großen IDs: %+v (%v)", rows, err)
	}
}

// Codex Runde 3 (B2): Beispielwerte erst schwärzen, dann kürzen – ein Geheimnis über der
// Kürzungsgrenze darf auch nicht als Anfang stehen bleiben.
func TestRedactedSampleSecretAtCut(t *testing.T) {
	secret := "Zugang-Geheim-0123456789-abc"
	cfg := map[string]string{"password": secret}
	// Das Geheimnis beginnt 10 Zeichen vor der Grenze von shortSample.
	v := strings.Repeat("w", maxSampleRunes-10) + secret + " Rest"
	if naive := shortSample(v); !strings.Contains(naive, secret[:10]) {
		t.Fatalf("Testaufbau: Grenze nicht im Geheimnis: %q", naive)
	}
	got := redactedSample(v, cfg)
	if strings.Contains(got, secret[:2]) || !strings.Contains(got, redacted) {
		t.Errorf("Teil des Geheimnisses im Beispielwert: …%s", got[len(got)-40:])
	}
	// Schon gekürzter Wert (Beispielwerte der Quellwerte): der Anfang wird geschwärzt.
	cut := shortSample(v)
	tail := redactSecretTail(cut, cfg)
	if strings.Contains(tail, secret[:10]) || !strings.HasSuffix(tail, redacted+"…") {
		t.Errorf("redactSecretTail: …%s", tail[len(tail)-40:])
	}
	// Ohne Kürzung und ohne Geheimnis am Ende bleibt alles, wie es ist.
	if s := redactSecretTail("Wert 42", cfg); s != "Wert 42" {
		t.Errorf("ungekürzt verändert: %q", s)
	}
	if s := redactSecretTail("Wert 42…", cfg); s != "Wert 42…" {
		t.Errorf("ohne Geheimnis verändert: %q", s)
	}
	// Auch über mcpIOOut bleibt nichts übrig.
	out, err := mcpIOOut(cfg, map[string]any{"beispiel": tail})
	if err != nil || strings.Contains(out, secret[:10]) {
		t.Errorf("mcpIOOut: %s (%v)", out, err)
	}
}
