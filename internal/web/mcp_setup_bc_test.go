package web

import (
	"slices"
	"strings"
	"testing"
)

// Wächter: Die Einstellungen einer neuen Export-Verbindung enthalten nie ein geheimes Feld.
func TestMCPSetupExportSettingsNoSecrets(t *testing.T) {
	for _, k := range setupExportSettingKeys {
		if connSecretFields[k] || setupSecretRe.MatchString(k) || k == "username" || k == "trust_cert" || k == "allow_write" || k == "route" {
			t.Errorf("Einstellung %q darf der KI-Zugang nicht setzen", k)
		}
	}
	for _, kind := range setupExportKinds() {
		if kind == "efficio" {
			t.Error("Efficio steht zur Wahl")
		}
		fields, _ := connectionKindFields("export", kind)
		for _, f := range []string{"password", "username", "trust_cert", "route", "allow_write", "tls_fingerprint"} {
			if !slices.Contains(fields, f) {
				continue
			}
			if _, err := setupExportConfig(kind, map[string]any{f: "x"}, ""); err == nil {
				t.Errorf("%s: %s angenommen", kind, f)
			}
		}
	}
}

// Adressen mit eingebetteten Zugangsdaten werden weder angenommen noch gezeigt.
func TestMCPSetupCredentialURLs(t *testing.T) {
	a := setupArea{Fields: []setupField{{Key: "url", Type: "text", Max: 500}, {Key: "cfg", Type: "map"}}}
	for _, u := range []string{"https://max:geheim@host/x", "//max@host/x", "https://host/x?api_key=abc", "https://host/x?a=1&token=abc"} {
		if err := a.check(map[string]any{"url": u}, false); err == nil {
			t.Errorf("%s angenommen", u)
		}
		if err := a.check(map[string]any{"cfg": map[string]any{"url": u}}, false); err == nil {
			t.Errorf("%s in einer Einstellung angenommen", u)
		}
		if got := setupRedact(u).(string); got == u {
			t.Errorf("%s nicht ausgeblendet", u)
		}
	}
	for _, u := range []string{"https://host/x?seite=2", "/grafana/d/abc?orgId=1", "info@firma.de", "https://www.firma.de/kontakt"} {
		if err := a.check(map[string]any{"url": u}, false); err != nil {
			t.Errorf("%s abgelehnt: %v", u, err)
		}
		if got := setupRedact(u).(string); got != u {
			t.Errorf("%s verändert: %s", u, got)
		}
	}
}

// Signierte Adressen und prozentkodierte Parameternamen zählen als Zugangsdaten.
func TestMCPSetupSignedURLs(t *testing.T) {
	a := setupArea{Fields: []setupField{{Key: "url", Type: "text", Max: 2000}}}
	for _, u := range []string{
		"https://b.s3.amazonaws.com/x?X-Amz-Algorithm=AWS4&X-Amz-Signature=geheimwert",
		"https://b.s3.amazonaws.com/x?X-Amz-Credential=geheimwert",
		"https://storage.googleapis.com/x?X-Goog-Signature=geheimwert",
		"https://a.blob.core.windows.net/x?sv=2022-11-02&se=2030-01-01&sr=b&sig=geheimwert",
		"https://a.blob.core.windows.net/x?sv=geheimwert&se=geheimwert",
		"https://host/x?to%6Ben=geheimwert",
		"https://host/x?X%2DAmz%2DSignature=geheimwert",
		"https://host/x?api%255Fkey=geheimwert",
		"https://host/x?a=1;sessionToken=geheimwert",
		"https://host/x?__token__=geheimwert",
		"https://host/x?%5F%5Ftoken%5F%5F=geheimwert",
		"https://host/x?-key-=geheimwert",
		"https://host/x?_secret_=geheimwert",
		"https://host/x?__password__=geheimwert",
		"https://host/x?a=1&__sig__=geheimwert",
		"https://host/x?token[]=geheimwert",
		"https://host/x#access_token=geheimwert",
		`<a href="https://host/x?a=1&amp;s&#105;g=geheimwert">x</a>`,
		"https://host/weiter?ziel=https%3A%2F%2Fandere%2F%3Ftoken%3Dgeheimwert",
	} {
		if err := a.check(map[string]any{"url": u}, false); err == nil {
			t.Errorf("%s angenommen", u)
		}
		if got := setupRedact(u).(string); strings.Contains(got, "geheimwert") {
			t.Errorf("%s nicht ausgeblendet: %s", u, got)
		}
	}
	for _, u := range []string{"https://host/x?sv=1", "https://host/x?sortkey=name&q=50%+Rabatt", "https://host/x?design=2&monkey=3"} {
		if err := a.check(map[string]any{"url": u}, false); err != nil {
			t.Errorf("%s abgelehnt: %v", u, err)
		}
		if got := setupRedact(u).(string); got != u {
			t.Errorf("%s verändert: %s", u, got)
		}
	}
}

// Was nur als Vorschlag geht (Spalte „nur Vorschlag“ des Entwurfs).
func TestMCPSetupProposalRules(t *testing.T) {
	only := map[string]bool{"exportverbindungen": true, "einkaufsbericht": true, "signaturen": true, "firma": true,
		"erscheinungsbild": true, "benachrichtigungen": true}
	for _, a := range setupAreas() {
		if a.ProposeOnly != only[a.Key] {
			t.Errorf("%s: nur Vorschlag = %v", a.Key, a.ProposeOnly)
		}
	}
	rule := func(area string, cur, changed map[string]any) bool {
		a, ok := setupAreaByKey(area)
		if !ok || a.NeedsProposal == nil {
			t.Fatalf("%s ohne Vorschlagsregel", area)
		}
		return a.NeedsProposal(cur, changed) != ""
	}
	web := map[string]any{"url": "https://example.org"}
	graf := map[string]any{"url": "/grafana/d/x"}
	if !rule("folien", nil, web) || !rule("folien", web, map[string]any{"title": "x"}) || !rule("folien", graf, web) || rule("folien", graf, map[string]any{"title": "x"}) {
		t.Error("Folien mit Internetadresse")
	}
	if !rule("exportzuordnungen", map[string]any{"enabled": true}, nil) || rule("exportzuordnungen", map[string]any{"enabled": false}, nil) {
		t.Error("Zuordnungen eingeschalteter Verbindungen")
	}
	if !rule("exportvorlagen", map[string]any{"in_use": true}, nil) || rule("exportvorlagen", map[string]any{"in_use": false}, nil) || rule("exportvorlagen", nil, nil) {
		t.Error("Vorlagen eingeschalteter Verbindungen")
	}
	for _, u := range []string{`/\evil.example/x`, "/\t/evil.example", "//evil.example", `https:\\evil.example`} {
		if !setupInternetURL(u) {
			t.Errorf("%q gilt nicht als Internetadresse", u)
		}
	}
	board := map[string]any{"blocks": []any{map[string]any{"type": "webseite", "config": map[string]any{"url": "https://example.org"}}}}
	if !rule("leitstaende", nil, board) || rule("leitstaende", nil, map[string]any{"name": "x"}) {
		t.Error("Leitstand mit Webseite")
	}
}

func TestMCPSetupBoardBlocks(t *testing.T) {
	old := []BoardBlock{{ID: "d1", Type: "dokumente", Config: map[string]string{"docs": "a", "title": "Alt"}}}
	for _, typ := range []string{"grafana", "dashboard", "dokumente", "unbekannt"} {
		if _, err := setupBoardBlocks(old, []BoardBlock{{ID: "neu", Type: typ}}); err == nil {
			t.Errorf("%s neu angenommen", typ)
		}
	}
	got, err := setupBoardBlocks(old, []BoardBlock{{ID: "d1", Type: "dokumente", Config: map[string]string{"docs": "fremd", "title": "Neu"}}})
	if err != nil || got[0].Config["docs"] != "a" || got[0].Config["title"] != "Neu" {
		t.Errorf("vorhandener Baustein: %+v %v", got, err)
	}
}

// Ergänzende Listen zeigen nur, was sich ändert.
func TestMCPSetupMergeView(t *testing.T) {
	before := []any{map[string]any{"id": "1", "field_name": "a"}, map[string]any{"id": "2", "field_name": "b"}}
	after := []any{map[string]any{"id": "2", "field_name": "c"}, map[string]any{"field_name": "neu"}}
	old, neu := setupMergeView(before, after)
	if len(old) != 1 || len(neu) != 2 {
		t.Errorf("Ansicht: %v -> %v", old, neu)
	}
}
