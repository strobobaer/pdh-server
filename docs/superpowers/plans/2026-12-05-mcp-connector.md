# KI-Zugang als Connector, Schreiben über MCP – Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Claude verbindet sich über die PDH-eigene Anmeldung als Connector und bearbeitet im PDH Störungen, Tickets, Aufgaben und Einstellungen mit genau den Rechten der Person – vorher wird die Anmeldung des PDH gegen Raten und gegen Karten von außen abgesichert.

**Architecture:** Das Paket hat sieben auslieferbare Teile mit je eigener Korrekturversion. **Dieser Plan schreibt Teil 1 (Paket 0a „Innen und außen, Bremse“) vollständig aus; die Teile 2 bis 7 stehen am Ende als knappe Gliederung** (Ziel, Dateien, Schnittstellen, Abhängigkeiten) und bekommen vor ihrem Bau je einen eigenen ausgeschriebenen Plan (`docs/superpowers/plans/2026-12-xx-mcp-connector-teil<N>.md`). Teil 1 führt **eine** Funktion ein, die für jede Anfrage entscheidet, woher sie kommt (`requestOrigin`), **eine** Prüfung für Passwörter und **eine** für Karten (`auth_check.go`) mit gemeinsamer Bremse in der Datenbank (`auth_throttle`); alle Anmeldewege rufen nur noch diese auf.

**Tech Stack:** Go (Modul `pdh`, chi, pgx v5, zerolog, golang-jwt), PostgreSQL, Go-Vorlagen (`web/templates`), `net/netip`. Teil 2 bringt `github.com/go-webauthn/webauthn` (neueste Version) dazu.

**Spec:** `docs/superpowers/specs/2026-12-05-mcp-connector-schreiben-design.md` (vom Anwender am 05.12.2026 bestätigt: „Ki Connektor passt“). Projektregeln: `AGENTS.md` bis „Arbeitsweise und offene Punkte“.

## Schnitt in Teile

| Teil | Inhalt (Entwurf) | Version | Migration | Rechte |
|---|---|---|---|---|
| **1** | Paket 0a: innen/außen, Haken an Netzen, Karten nur von erlaubten Stellen, Bremse, zentrale Prüfung | **0.82.111** | **254** `254_auth_origin` | keins neu (`system.server_config`, `system.network`) |
| 2 | Paket 0b: Passkeys, „Außerhalb nur mit Passkey“ | 0.82.112 | 255 `255_passkeys` | keins neu |
| 3 | Paket 1: OAuth-Anmeldung, Connector, Freigabeseite | 0.82.113 | 256 `256_mcp_connector` | `mcp.connect` |
| 4 | Paket 2: Störungen, Tickets, Aufgaben bearbeiten | 0.82.114 | 257 `257_mcp_work` | `mcp.work` |
| 5 | Paket 3 Teil a: Einrichten (Wartung, Kategorien, Gründe …) | 0.82.115 | 258 `258_mcp_setup` | `mcp.setup` |
| 6 | Paket 3 Teil b: Etiketten, Export, Folien, Firmenvorgaben | 0.82.116 | 259 (nur falls Vorschlagsarten dazukommen) | – |
| 7 | Paket 3 Teil c: Signaturen, Firmenstammdaten, Benachrichtigungsregeln (nur Vorschläge) | 0.82.117 | 260 (nur falls nötig) | – |

Versions- und Migrationsnummern gelten unter der Annahme: `main` 0.82.108, 0.82.109 (Rückmeldung, Migration 253) und 0.82.110 (Reste) kommen vorher. Sind sie beim Merge eines Teils schon anders vergeben, gilt die nächste freie Korrekturversion bzw. Nummer (AGENTS.md „Prüfung vor jedem Merge“).

## Global Constraints

- Version nur in `VERSION`, Änderungen in `CHANGELOG.md` (`## [x.y.z] – JJJJ-MM-TT`, Punkte unter `### Neu`/`### Geändert`/`### Behoben`/`### Sicherheit`, ein Satz je Punkt, Anwendersprache). Jeder Teil = nächste Korrekturversion, nie eine Nebenversion. `TestChangelogMatchesVersion` muss grün sein.
- Neue Migrationen mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen` in `migrations/checksums.txt` eintragen; nur hinzufügend; keine Nummer doppelt.
- **Nie ohne Recht:** Jede neue Seite, Aktion, Route und jedes Werkzeug prüft ein Recht (`h.hasPerm`, für einen Datensatz `h.hasPermRec`) samt Abteilung. Neue Rechte per Migration, Kategorie „KI-Zugang“, an die Rollen, die es bisher durften; Bereichsadministrator des KI-Zugangs ist `mcp.admin`. Neue POST-Wege unter `/admin/…` bekommen eine Zeile in `gateRules` (`perm_gate.go`).
- **Schreiben in ein externes System erst mit der neuen Anmeldung** (ab Teil 3) und nur über den scharfen Abgleich, nie direkt durch ein KI-Werkzeug.
- **Scharfschalten eines Abgleichs nur durch einen Menschen im PDH** – kein Werkzeug ruft `Store.Arm` (nur `sync_ops.go`).
- **Zugangsdaten nie im Protokoll oder in Antworten:** keine Passwörter, Kartennummern (nur `maskUID`), Tokens, Codes, Passkey-Daten im Server-Protokoll, in `mcp_calls`, in Fehlermeldungen oder Werkzeug-Antworten. Fehlertexte für Personen über `database.UserError`/`errText`/`response.Fail`.
- **Jedes Werkzeug prüft Recht und Abteilung der Person**; ein KI-Zugang kann nie mehr als die Person im Web.
- **Terminals:** Karten nur über erlaubte Netze bzw. (Schalter an) nur gekoppelte Terminals aus dem Tailnet; innen Anmeldung per Karte, außen Passkey (ab Teil 2). Der Nachweis „gekoppelt“ ist immer das Geräte-Geheimnis (Geräte-Token mit Claim `device`), nie eine Kopfzeile wie `X-Terminal-Route` und nie ein Formularfeld.
- **Bestehende Schlüssel `pdhmcp_…` bleiben gültig** und behalten genau ihre heutigen Möglichkeiten (der Entwurf ändert daran nichts; Teil 4 gibt Schreib-Schlüsseln von Personen mit `mcp.work` die neuen Werkzeuge – steht dann im Änderungsprotokoll).
- **Im Zweifel außerhalb:** Kann das PDH die Herkunft nicht sicher bestimmen oder die Netz-Einstellungen nicht lesen, gilt die Anfrage als außerhalb.
- Adressen für Anmeldung und Connector nur aus `PDH_PUBLIC_URL`, nie aus `Host` oder Kopfzeilen der Anfrage. Das PDH ruft dafür nichts im Internet ab.
- Integrationen sind optional: Ohne Tailscale, Cloudflare, Connector und Passkeys läuft das PDH wie heute.
- Handbuch (`web/templates/help.gohtml`, Skizzen `widgets/help_figures.gohtml`) und Übersetzungen (`web/i18n/{en,mk,ro,tr}.json`, `TestI18nCatalogsComplete`) im selben Schritt; Sprache aller Texte, Commits und Hinweise: Deutsch.
- Oberfläche in Fiori und Fluent, hell und dunkel, 320–1366 px prüfen; Farben/Abstände nur aus `web/static/ui/tokens.css`; keine neuen Regeln inline in `base.gohtml`; `TestColorLiteralsRatchet` darf nicht steigen.
- Tests: `go vet ./...`, `go test ./...` und `go test -tags integration ./...` in Git Bash gegen die Labor-Datenbank (`PDH_TEST_DSN`); Integrationstests nutzen `newATEnv(t)`.
- Teil 3 wird vor dem Merge zusätzlich einer eigenen Sicherheitsprüfung (Claude und Codex) unterzogen; die echte Abnahme mit claude.ai macht der Anwender auf 10.10.0.202 mit Sicherung.

## Review Focus

1. Kette Cloudflare-Tunnel → nginx → PDH (`X-Forwarded-For: <gefälscht>, <Client>, 127.0.0.1` von 127.0.0.1): Die Absenderadresse ist der rechteste Eintrag, der nicht Loopback ist; die Anfrage gilt als außerhalb; ein gefälschter erster Eintrag ändert weder Absender noch Zone (Test in Aufgabe 1).
2. IPv4 in IPv6-Schreibweise (`[::ffff:10.10.20.5]:5123`) und Adressen mit Zone (`fe80::1%eth0`) werden vor jedem Vergleich normalisiert; sonst fiele ein LAN-Gerät aus „innerhalb“ (Test in Aufgabe 1).
3. Dasselbe Konto über E-Mail, Benutzername und andere Groß-/Kleinschreibung zählt in **einen** Bremszähler; sonst verdoppeln sich die Versuche (Test in Aufgabe 4).
4. Am Spiegel (Datenbank nur lesen) darf die Bremse nie mit einem Schreibfehler die Anmeldung abbrechen; sie zählt im Speicher und antwortet bei Sperre auf richtiges und falsches Passwort gleich (Test in Aufgabe 4).
5. Fällt das Lesen der Bremse oder der Netz-Einstellungen aus (Datenbankfehler), wird die Anmeldung mit „Anmeldung gerade nicht möglich“ abgelehnt bzw. die Anfrage als außerhalb behandelt – nie stillschweigend durchgelassen (Tests in Aufgaben 2 und 4).

## Entscheidungen beim Planen (Entwurf lässt offen)

- Grenze je Absender: 20 Fehlversuche (Passwort und Karte zusammen) in 10 Minuten → 15 Minuten gesperrt.
- Wartezeit je Konto: ab dem 5. Fehlversuch 30 s, danach je Fehlversuch verdoppelt, höchstens 15 min; der Zähler vergisst nach 24 h ohne Fehlversuch, eine erfolgreiche Anmeldung setzt ihn zurück.
- Ohne Haken „Gilt als innerhalb“ an irgendeinem Netz gelten private Adressen (RFC 1918, `fc00::/7`) als innerhalb – passend zur Kartenregel „private Adressen ja“.
- Tailnet-Adressen (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`) zählen als Tailnet direkt **und** über einen Proxy auf demselben Rechner (nginx), nie mit Cloudflare-Merkmal.
- Systembenutzer, die sich von außerhalb mit Passwort anmelden, bekommen die normale Sitzungsdauer statt „läuft nicht ab“.
- `CF-Connecting-IP` ist nur Merkmal „Cloudflare“, nie Quelle der Absenderadresse; die Adresse kommt immer aus dem rechtesten Nicht-Loopback-Eintrag von `X-Forwarded-For`. `easyClient` nutzt danach dieselbe Funktion.
- „Du kommst gerade aus: …“ steht auf Netzwerk, Server-Einstellungen und Core-Einstellungen.
- Netz mit Haken löschen oder seinen Bereich ändern verlangt zusätzlich `system.server_config`.
- Schalter „Karten nur über das Tailnet“ lässt sich einschalten, sobald mindestens ein aktives gekoppeltes Terminal seine letzte Statusabfrage (höchstens 10 Minuten alt) aus dem Tailnet geschickt hat.
- Leitstand außerhalb der erlaubten Stellen: handelt die angemeldete Person selbst (wenn sie aus Instandhaltung/IT ist), sonst „Bitte anmelden“.
- Sitzungen tragen die Claims `amr` (`pwd`, `card`, ab Teil 2 `passkey`, sonst `sso`) und `loc` (`innen`, `aussen`, `server`).

---

## Vorbereitung (vor Aufgabe 1)

- [ ] `D:/pdh-mcp`, Branch `feature/mcp-schreiben`: `git fetch origin main && git merge origin/main` (Konflikte zugunsten von `main`), danach `cat VERSION` (erwartet ≥ 0.82.108) und `ls migrations | sort | tail -3` (höchste Nummer auf `main`). Steht 253 oder 254 schon auf `main`, alle Nummern dieses Plans entsprechend verschieben.
- [ ] `go build ./... && go vet ./...` – grün, bevor gebaut wird.

---

### Aufgabe 1: Herkunft einer Anfrage (eine Funktion für das ganze PDH)

**Files:**
- Create: `internal/web/auth_origin.go`
- Modify: `internal/web/easy_mode.go:194-214` (`easyClient` nutzt `originAddr`)
- Test: `internal/web/auth_origin_test.go`

**Interfaces:**
- Produces:
  - `type originVia string` mit `viaServer = "server"`, `viaDirect = "direkt"`, `viaProxy = "proxy"`, `viaCloudflare = "cloudflare"`, `viaForeign = "fremde-kopfzeilen"`, `viaUnknown = "unbekannt"`
  - `func originAddr(r *http.Request) (netip.Addr, originVia)` – ohne Datenbank
  - `var tailnetPrefixes = []netip.Prefix{100.64.0.0/10, fd7a:115c:a1e0::/48}`
  - `func isTailnetAddr(a netip.Addr) bool`
  - `func senderKey(a netip.Addr) string` → `"absender:" + a.String()` bzw. `"absender:unbekannt"`

Regeln für `originAddr` (in dieser Reihenfolge):
1. `RemoteAddr` lesen, `Unmap()`, Zone entfernen; nicht lesbar → `(Addr{}, viaUnknown)`.
2. Weiterleitungs-Kopfzeilen = `X-Forwarded-For`, `X-Real-IP`, `Forwarded`; Cloudflare-Merkmale = `CF-Connecting-IP`, `Cf-Ray`, `Cdn-Loop`.
3. Absender nicht Loopback: trägt die Anfrage eine der Kopfzeilen oder Merkmale → `(remote, viaForeign)`, sonst `(remote, viaDirect)`.
4. Absender Loopback ohne Kopfzeilen und Merkmale → `(remote, viaServer)`.
5. Absender Loopback mit Kopfzeilen: Adresse = rechtester Eintrag von `X-Forwarded-For`, der eine gültige Adresse und nicht Loopback ist (normalisiert); keiner → `(Addr{}, viaUnknown)`. Mit Cloudflare-Merkmal → `viaCloudflare` (auch ohne Adresse), sonst `viaProxy`.

- [ ] **Step 1: Failing test schreiben**

```go
func TestOriginAddr(t *testing.T) {
	cases := []struct {
		remote string
		hdr    map[string]string
		addr   string
		via    originVia
	}{
		{"10.10.20.5:5123", nil, "10.10.20.5", viaDirect},
		{"[::ffff:10.10.20.5]:5123", nil, "10.10.20.5", viaDirect},
		{"[fe80::1%eth0]:5123", nil, "fe80::1", viaDirect},
		{"10.10.20.5:5123", map[string]string{"X-Forwarded-For": "1.2.3.4"}, "10.10.20.5", viaForeign},
		{"10.10.20.5:5123", map[string]string{"Cf-Ray": "abc"}, "10.10.20.5", viaForeign},
		{"127.0.0.1:4000", nil, "127.0.0.1", viaServer},
		{"[::1]:4000", nil, "::1", viaServer},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "9.9.9.9, 10.10.20.5"}, "10.10.20.5", viaProxy},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "6.6.6.6, 203.0.113.7, 127.0.0.1", "Cf-Ray": "x"}, "203.0.113.7", viaCloudflare},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "10.10.20.5", "CF-Connecting-IP": "10.10.20.9"}, "10.10.20.5", viaCloudflare},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "kaputt"}, "", viaUnknown},
		{"127.0.0.1:4000", map[string]string{"Forwarded": "for=1.2.3.4"}, "", viaUnknown},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "127.0.0.1", "Cdn-Loop": "cloudflare"}, "", viaCloudflare},
	}
	// je Fall: httptest.NewRequest, RemoteAddr setzen, Kopfzeilen setzen,
	// got, via := originAddr(r); Vergleich got.String() (leer bei !IsValid) und via.
}

func TestSenderKeyIgnoresCloudflareHeader(t *testing.T) {
	// gleicher Absender 127.0.0.1 + XFF "203.0.113.7", einmal mit CF-Connecting-IP "1.1.1.1", einmal ohne:
	// senderKey(originAddr(..)) beide "absender:203.0.113.7"
}

func TestEasyClientUsesOriginAddr(t *testing.T) {
	// 127.0.0.1 + XFF "203.0.113.7" + CF-Connecting-IP "1.1.1.1" → easyClient == "203.0.113.7"
}
```

- [ ] **Step 2:** `go test ./internal/web -run 'TestOriginAddr|TestSenderKey|TestEasyClientUsesOriginAddr'` → FAIL (`undefined: originAddr`).
- [ ] **Step 3:** `originAddr`, `isTailnetAddr`, `senderKey` in `internal/web/auth_origin.go` nach den Regeln oben; `easyClient` gibt `originAddr(r)` als Text zurück (ungültig → `clientIP(r)` wie bisher).
- [ ] **Step 4:** Tests von Step 2 und `go test ./internal/web -run 'Easy'` → PASS.
- [ ] **Step 5:** Commit `Herkunft der Anfrage: eine Funktion für Absender und Weg (0.82.111)`.

---

### Aufgabe 2: Migration 254 und Netz-Einstellungen für innen/außen

**Files:**
- Create: `migrations/254_auth_origin.up.sql`, `internal/web/auth_nets.go`
- Modify: `internal/web/auth_origin.go` (Einteilung), `migrations/checksums.txt`
- Test: `internal/web/auth_nets_test.go`, `internal/web/auth_nets_integration_test.go`

**Interfaces:**
- Consumes: `originAddr`, `isTailnetAddr` (Aufgabe 1)
- Produces:
  - `type namedPrefix struct { P netip.Prefix; Name string }`
  - `type authNetConfig struct { Inside, Cards []namedPrefix; TailnetOnly bool; Broken bool }` mit `AnyInside()`/`AnyCards()` (= Liste nicht leer)
  - `const keyAuthCardsTailnetOnly = "auth_cards_tailnet_only"` (`app_settings`, `"1"` = an)
  - `func (h *Handler) authNets(ctx context.Context) authNetConfig` – 30 s zwischengespeichert je Server; Datenbankfehler → `authNetConfig{Broken: true}` und Warnung im Protokoll
  - `func (h *Handler) forgetAuthNets()`
  - `func segmentPrefixes(subnet string, extra []string) ([]netip.Prefix, error)`
  - `func authRangeOK(p netip.Prefix) (ok bool, why string)`
  - `type requestOrigin struct { Addr netip.Addr; Via originVia; Inside, CardNet, Tailnet bool; Net string }`
  - `func classifyOrigin(a netip.Addr, via originVia, cfg authNetConfig) requestOrigin`
  - `func (o requestOrigin) Zone() string` → `"server"`, `"innen"` oder `"aussen"`
  - `func (o requestOrigin) Label(lang string) string` – z. B. „Firmennetz „Büro“ (10.10.20.5)“, „Tailnet (100.101.1.2)“, „außerhalb über Cloudflare (203.0.113.7)“, „dieser Server“, „außerhalb (Herkunft unbekannt)“
  - `func (h *Handler) requestOrigin(r *http.Request) requestOrigin`

Migration (genau so):

```sql
-- 254_auth_origin.up.sql – Anmeldung absichern (0.82.111, Entwurf 2026-12-05 Paket 0a):
-- Haken je Netz, weitere Adressbereiche, Herkunft der Terminals, gemeinsame Bremse.
ALTER TABLE net_segments
    ADD COLUMN IF NOT EXISTS extra_subnets  text[]  NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS counts_inside  boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS cards_allowed  boolean NOT NULL DEFAULT false;
ALTER TABLE terminal_devices
    ADD COLUMN IF NOT EXISTS last_origin    text CHECK (last_origin IN ('tailnet', 'innen', 'aussen')),
    ADD COLUMN IF NOT EXISTS last_origin_at timestamptz;
CREATE TABLE IF NOT EXISTS auth_throttle (
    key           text PRIMARY KEY,        -- 'konto:<zone>:<user-id | n:name>' oder 'absender:<adresse>'
    fails         integer     NOT NULL DEFAULT 0,
    window_start  timestamptz NOT NULL DEFAULT now(),
    blocked_until timestamptz,
    notified_at   timestamptz,
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_auth_throttle_updated ON auth_throttle (updated_at);
```

Regeln `classifyOrigin`:
- `viaServer` → `Inside = true`, `Net = "dieser Server"`, `CardNet = false`, `Tailnet = false`.
- `viaCloudflare`, `viaForeign`, `viaUnknown` oder `cfg.Broken` → alles `false`.
- `Tailnet = isTailnetAddr(a)` bei `viaDirect`/`viaProxy`.
- `Inside`: mit `AnyInside()` genau dann, wenn `a` in einem `Inside`-Bereich liegt; sonst `a.IsPrivate()`.
- `CardNet`: mit `AnyCards()` genau dann, wenn `a` in einem `Cards`-Bereich liegt; sonst `a.IsPrivate()`.
- `Net`: Name des Netzes mit dem längsten passenden Präfix (aus beiden Listen).

`authRangeOK` lehnt ab: IPv4 mit weniger als 8 Bit, IPv6 mit weniger als 32 Bit, Loopback, unspezifiziert, Multicast, Link-Local und jeden Bereich, der nicht ganz privat (`IsPrivate`) und nicht ganz in `tailnetPrefixes` liegt. Gründe als ganze Sätze („Bereiche größer als /8 sind für „innerhalb“ nicht erlaubt.“ …).

- [ ] **Step 1: Failing tests schreiben**

```go
func TestClassifyOriginDefault(t *testing.T) {
	cfg := authNetConfig{}
	// 10.10.20.5 direkt  → Inside, CardNet, !Tailnet, Zone "innen"
	// 203.0.113.7 direkt → !Inside, !CardNet, Zone "aussen"
	// 100.101.1.2 direkt → Tailnet, !Inside (nicht privat), !CardNet
	// 100.101.1.2 proxy  → Tailnet
	// 10.10.20.5 cloudflare → !Inside, !CardNet, !Tailnet
	// 127.0.0.1 server   → Inside, Zone "server"
	// authNetConfig{Broken: true}, 10.10.20.5 direkt → Zone "aussen", !CardNet
}

func TestClassifyOriginWithFlags(t *testing.T) {
	cfg := authNetConfig{
		Inside: []namedPrefix{{netip.MustParsePrefix("10.10.20.0/24"), "Büro"}},
		Cards:  []namedPrefix{{netip.MustParsePrefix("10.10.30.0/24"), "Werkstatt"}},
	}
	// 10.10.20.5 → Inside, !CardNet, Net "Büro"
	// 10.10.30.5 → !Inside, CardNet, Net "Werkstatt"
	// 10.10.40.5 → !Inside, !CardNet, Net ""
}

func TestAuthRangeOK(t *testing.T) {
	ok := []string{"10.10.20.0/24", "10.0.0.0/8", "192.168.1.0/24", "100.64.0.0/10", "100.101.0.0/16", "fd7a:115c:a1e0::/48", "fd00:1::/64"}
	bad := []string{"10.0.0.0/7", "0.0.0.0/0", "203.0.113.0/24", "127.0.0.0/8", "fe80::/64", "2001:db8::/32", "fd00::/31", "100.0.0.0/8"}
	// ok: authRangeOK == true; bad: false und why != ""
}

func TestSegmentPrefixes(t *testing.T) {
	// ("10.10.20.0/24", {"fd00:20::/64"}) → zwei Präfixe; ("", nil) → leer; ("kaputt", nil) → Fehler
}
```

Integration (`//go:build integration`):

```go
func TestAuthNetsIntegration(t *testing.T) {
	// Netz "ZZ-Büro" 10.99.20.0/24 mit counts_inside, Netz "ZZ-Halle" 10.99.30.0/24 + extra {"fd99:30::/64"} mit cards_allowed
	// h.authNets(ctx): Inside enthält 10.99.20.0/24 mit Name "ZZ-Büro", Cards enthält beide Präfixe von "ZZ-Halle"
	// app_settings auth_cards_tailnet_only = '1' → TailnetOnly true (nach h.forgetAuthNets())
	// Aufräumen: Netze und Einstellung löschen
}
```

- [ ] **Step 2:** `go test ./internal/web -run 'TestClassifyOrigin|TestAuthRangeOK|TestSegmentPrefixes'` → FAIL.
- [ ] **Step 3:** Migration anlegen; `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.
- [ ] **Step 4:** `auth_nets.go` (Laden aus `net_segments` mit `counts_inside OR cards_allowed`, Präfixe aus `subnet` + `extra_subnets`, Zwischenspeicher wie in `session_revoke.go`), `classifyOrigin`, `Zone`, `Label` (Texte über `tr`, Einträge in `web/i18n/*.json`), `requestOrigin` = `classifyOrigin(originAddr(r)…, h.authNets(ctx))`.
- [ ] **Step 5:** Unit-Tests → PASS; `go test -tags integration ./internal/web -run TestAuthNetsIntegration` → PASS; `go test ./pkg/database` → PASS.
- [ ] **Step 6:** Commit `Netze: innen/außen und Karten je Netz, Migration 254 (0.82.111)`.

---

### Aufgabe 3: Seite „Netzwerk“ – Haken, mehrere Bereiche, wer sie setzen darf

**Files:**
- Modify: `internal/web/network.go` (Formular, Speichern, Löschen, `NetSegment`), `internal/web/network_suggest_web.go:481-503` (`netAdopt`), `web/templates/network.gohtml`, `web/templates/help.gohtml` (Kapitel `netzwerk`), `web/i18n/*.json`
- Test: `internal/web/network_test.go`, `internal/web/network_auth_integration_test.go`

**Interfaces:**
- Consumes: `segmentPrefixes`, `authRangeOK`, `h.forgetAuthNets()` (Aufgabe 2); `h.canServerConfig(r)` (`server_config.go:141`); `h.notifyAdmins(ctx, body)` (`pdh_system.go:95`)
- Produces:
  - Felder in `NetSegment`: `ExtraSubnets []string`, `CountsInside, CardsAllowed bool`, `Flagged() bool`
  - `func networkSegmentForm(f url.Values) (seg netSegmentInput, errKey string)` ersetzt die bisherige Tupel-Rückgabe; `netSegmentInput{Name, Subnet, Purpose, Note string; VLAN *int; Extra []string; Inside, Cards bool}`
  - Fehlerschlüssel in `networkErrs`: `"extra"` (Bereich unlesbar), `"auth-range"` (mit Grund aus `authRangeOK`), `"auth-perm"` („Haken und Bereiche von Netzen mit Haken ändert nur, wer die Server-Einstellungen bearbeiten darf.“)

Regeln:
- Formular: Feld „Weitere Adressbereiche“ (eine Zeile je Bereich, IPv4 und IPv6, höchstens 8) und die Haken „Gilt als innerhalb“ und „Karten erlaubt“ mit kurzer Erklärung. Ohne `canServerConfig` sind die Haken sichtbar, aber deaktiviert, mit Grund.
- Speichern: Ändern sich Haken, oder hat das Netz (vorher oder nachher) einen Haken und ändern sich `subnet`/`extra_subnets` → `canServerConfig` nötig, sonst `auth-perm`. Ist nach dem Speichern ein Haken gesetzt, muss jeder Bereich `authRangeOK` bestehen und mindestens ein Bereich da sein. Danach `h.forgetAuthNets()`.
- Löschen eines Netzes mit Haken verlangt zusätzlich `canServerConfig`.
- `netAdopt`: ändert die Übernahme `subnet` eines Netzes mit Haken, setzt dieselbe Abfrage `counts_inside = false, cards_allowed = false`; nach dem Commit `h.notifyAdmins` mit „Netz „<Name>“: Adressbereich aus <UniFi/Omada> übernommen – die Haken „innerhalb“ und „Karten erlaubt“ wurden entfernt.“ und `h.forgetAuthNets()`.

- [ ] **Step 1: Failing tests**

```go
func TestNetworkSegmentFormAuth(t *testing.T) {
	// extra "fd00:20::/64\n10.10.21.0/24" + inside=on → seg.Extra len 2, seg.Inside, errKey ""
	// extra "kaputt" → errKey "extra"; 9 Zeilen → "extra"
	// inside=on, subnet "203.0.113.0/24" → errKey "auth-range"
	// inside=on, kein subnet, keine extra → errKey "auth-range"
}
```

```go
//go:build integration
func TestNetworkAuthFlagsIntegration(t *testing.T) {
	// Benutzer mit system.network ohne system.server_config: POST /admin/network/segments mit inside=on → Hinweis auth-perm, nichts gespeichert
	// Admin (system.server_config): dasselbe → gespeichert, counts_inside true
	// ohne system.server_config: Bereich des Netzes mit Haken ändern → auth-perm; Name ändern → erlaubt
	// ohne system.server_config, mit system.network_admin: Netz mit Haken löschen → abgelehnt
	// netAdopt mit geändertem Subnet für das Netz mit Haken → counts_inside und cards_allowed false, eine Systemnachricht an Administratoren
}
```

- [ ] **Step 2:** Tests ausführen → FAIL.
- [ ] **Step 3:** `network.go`, `network_suggest_web.go`, `network.gohtml` nach den Regeln; Handbuch-Kapitel `netzwerk` um einen „So geht's“-Kasten „Netze als innerhalb markieren und Karten erlauben“ (Schritte, wer es darf, was beim Übernehmen aus UniFi/Omada passiert).
- [ ] **Step 4:** Unit- und Integrationstests sowie `go test ./internal/web -run 'Network|Help|I18n'` → PASS.
- [ ] **Step 5:** Commit `Netzwerk: Haken „innerhalb“ und „Karten erlaubt“, mehrere Bereiche (0.82.111)`.

---

### Aufgabe 4: Bremse gegen Raten (gemeinsam für beide Server, Spiegel im Speicher)

**Files:**
- Create: `internal/web/auth_throttle.go`
- Test: `internal/web/auth_throttle_test.go`, `internal/web/auth_throttle_integration_test.go`

**Interfaces:**
- Consumes: `requestOrigin`, `senderKey` (Aufgaben 1–2); `h.Mirror().On`; `h.notifyAdmins`
- Produces:
  - Konstanten: `throttleFreeFails = 5`, `throttleFirstWait = 30 * time.Second`, `throttleMaxWait = 15 * time.Minute`, `throttleForget = 24 * time.Hour`, `senderMaxFails = 20`, `senderWindow = 10 * time.Minute`, `senderBlock = 15 * time.Minute`, `throttleNotifyEvery = time.Hour`
  - `func accountWait(fails int) time.Duration`
  - `func accountKey(zone, userID, identifier string) string` → `"konto:"+zone+":"+userID`, ohne Konto `"konto:"+zone+":n:"+strings.ToLower(strings.TrimSpace(identifier))`
  - `type throttleState struct { Fails int; BlockedUntil time.Time; Notify bool }`
  - `type throttleStore interface { Blocked(ctx context.Context, key string, now time.Time) (time.Time, error); FailAccount(ctx context.Context, key string, now time.Time) (throttleState, error); FailSender(ctx context.Context, key string, now time.Time) (throttleState, error); Reset(ctx context.Context, key string) error }`
  - `type dbThrottle struct{ db *pgxpool.Pool }`, `type memThrottle struct{ mu sync.Mutex; m map[string]*throttleRow }`
  - `func (h *Handler) throttle() throttleStore` – Spiegel (`h.Mirror().On`) oder `h.db == nil` → ein gemeinsamer `memThrottle` des Handlers, sonst `dbThrottle`

Regeln:
- `accountWait`: unter 5 → 0; 5 → 30 s; jeder weitere Fehlversuch verdoppelt; höchstens 15 min.
- `FailAccount`: Zeile älter als `throttleForget` beginnt bei 1; sonst `fails+1`; `blocked_until = now + accountWait(fails)` wenn > 0. `Notify = true`, wenn gesperrt und `notified_at` leer oder älter als 1 h – `notified_at` wird in derselben Anweisung gesetzt (`INSERT … ON CONFLICT … RETURNING`, kein zweiter Server meldet dasselbe).
- `FailSender`: Fenster älter als 10 min → `fails = 1`, `window_start = now`; sonst `fails+1`; ab 20 → `blocked_until = now + 15 min`.
- Jeder `Fail…`-Aufruf löscht Zeilen mit `updated_at < now() - 2 days` (Index aus Migration 254).
- `Blocked`: `blocked_until` in der Zukunft → Zeitpunkt, sonst Nullwert. Fehlversuche während der Sperre werden nicht gezählt (die Prüfung ruft `Fail…` dann nicht auf).

- [ ] **Step 1: Failing tests**

```go
func TestAccountWait(t *testing.T) {
	want := map[int]time.Duration{0: 0, 4: 0, 5: 30 * time.Second, 6: time.Minute, 7: 2 * time.Minute,
		8: 4 * time.Minute, 9: 8 * time.Minute, 10: 15 * time.Minute, 40: 15 * time.Minute}
}

func TestAccountKeyNormalizes(t *testing.T) {
	// accountKey("aussen", "", " Erika@Firma.DE ") == accountKey("aussen", "", "erika@firma.de")
	// accountKey("innen", "u1", "x") != accountKey("aussen", "u1", "x")
}

func TestMemThrottle(t *testing.T) {
	// 4× FailAccount → nicht gesperrt; 5. → BlockedUntil = now+30s, Notify true; 6. sofort danach → Notify false
	// Blocked(now+29s) gesperrt, Blocked(now+31s) frei; nach 25 h FailAccount → Fails 1
	// FailSender 19× → frei; 20. → BlockedUntil = now+15min; nach 11 min Fenster neu
}
```

```go
//go:build integration
func TestDBThrottleSharedAcrossServers(t *testing.T) {
	// zwei Handler auf demselben Pool (zwei Server): je 3 FailAccount auf denselben Schlüssel → Fails 6, gesperrt
	// Notify genau einmal über beide Handler; Reset → Blocked frei
	// 50 parallele FailSender → Fails 50 (keine verlorenen Zählungen)
}

func TestThrottleOnMirrorUsesMemory(t *testing.T) {
	// Handler mit Mirror().On = true und Pool mit nur lesendem Benutzer (SET default_transaction_read_only): FailAccount liefert keinen Fehler, zählt im Speicher
}
```

- [ ] **Step 2:** Tests → FAIL.
- [ ] **Step 3:** `auth_throttle.go` nach den Regeln.
- [ ] **Step 4:** `go test ./internal/web -run 'TestAccountWait|TestAccountKey|TestMemThrottle'` und `go test -tags integration ./internal/web -run 'Throttle'` → PASS.
- [ ] **Step 5:** Commit `Anmeldung: Bremse je Konto (innen/außen getrennt) und je Absender (0.82.111)`.

---

### Aufgabe 5: Eine Prüfung für Passwörter – alle Wege

**Files:**
- Create: `internal/web/auth_check.go`, `internal/web/auth_check_guard_test.go`, `internal/core/users/guard_bcrypt_test.go`
- Modify: `internal/web/handler.go:2681-2710` (`LoginPost`), `handler.go:4531-4575` (`OverrideLoginWeb`), `internal/web/maint_lock.go:619-652` (`maintLoginPost`), `internal/web/password.go:232-…` (`AccountPasswordWeb`), `internal/web/terminal_login.go:97-116` (Art `password`), `internal/web/api_guard.go:27-33` (`GuardAPI`), `internal/core/users/handler.go:15-97` (Hook `LoginCheck`), `internal/core/users/service.go:253-265` (`ChangePassword` nutzt `VerifyPassword`), `internal/core/users/service.go` (`TokenTTL()`), Tests mit `h.loginFn` (`maint_lock_test.go`, `mirror_test.go`)
- Test: `internal/web/auth_check_test.go`, `internal/web/auth_check_integration_test.go`

**Interfaces:**
- Consumes: `h.requestOrigin(r)`, `senderKey`, `accountKey`, `h.throttle()` (Aufgaben 1–4); `users.VerifyPassword`
- Produces:
  - `type authOutcome struct { User *users.User; Origin requestOrigin; OK bool; Wait time.Duration; Msg string /* für die Person */; Reason string /* fürs Protokoll */ }`
  - `func (h *Handler) checkPassword(r *http.Request, identifier, password, method string) authOutcome`
  - `func (h *Handler) checkCurrentPassword(r *http.Request, u *users.User, current string) authOutcome` (Mein Konto; Konto ohne Passwort → OK)
  - `func (h *Handler) issueSession(u *users.User, amr string, o requestOrigin) (string, error)` – Claims `amr`, `loc` (= `o.Zone()`); Systembenutzer nur bei `loc` ≠ `aussen` mit 10 Jahren, sonst `h.users.TokenTTL()`
  - Test-Hook `h.userLookupFn func(ctx context.Context, identifier string) (*users.User, error)` ersetzt `h.loginFn` (nil → `h.users.GetByIdentifier`)
  - in `users`: `func (s *Service) TokenTTL() time.Duration`; `Handler.LoginCheck func(r *http.Request, identifier, password string) (token string, u *User, status int, msg string)` – nil → 503 „anmeldung nicht verfügbar“
  - Texte: `msgAuthBad = "Ungültige Anmeldedaten"`, `msgAuthWait = "Zu viele Fehlversuche. Bitte in %d Minuten erneut versuchen."` (aufgerundet, mindestens 1), `msgAuthDown = "Anmeldung gerade nicht möglich. Bitte später erneut versuchen."`

Ablauf `checkPassword`: Herkunft → Absender gesperrt? → Konto nachschlagen (`userLookupFn`) → Schlüssel `accountKey(o.Zone(), id, identifier)` gesperrt? → bei Sperre ohne Vergleich ablehnen (`msgAuthWait`, gleich für bekannte und unbekannte Konten) → sonst `VerifyPassword` (unbekannt: gegen leeren Hash, gleiche Dauer) → falsch: `FailAccount` und `FailSender`, bei `Notify` Warnung „anmeldung gebremst“ (Bereich `auth`, Konto, Zone, Absender) und `h.notifyAdmins` „Viele falsche Passwörter für <Name/Anmeldename> von <innerhalb/außerhalb> – Anmeldung vorübergehend gebremst.“ → richtig: `Reset` des Kontoschlüssels. Fehler der Bremse → `msgAuthDown`, `OK = false`. Jeder Ausgang schreibt genau einen `authLog`; Passwörter nie.

Wege und was sie danach tun:
- `/login`: `checkPassword(…, "passwort")`, danach Spiegel-Regel und Pflichtwechsel wie heute, Token aus `issueSession(u, "pwd", o)`.
- `/wartung/anmelden`: dasselbe mit `"wartung"`; Fehlermeldung auf dem Wartungsbildschirm.
- `/override-login`: `"override"`; bei Sperre `?override_error=gebremst` (Text im Kopf ergänzen); Token mit `override: true` und `amr`/`loc`.
- Mein Konto: `checkCurrentPassword` vor `ChangePassword`; Sperre zeigt `msgAuthWait`.
- `/terminal/login` Art `password`: `checkPassword(…, "terminal")` zusätzlich zur Grenze je Terminal.
- `POST /api/v1/users/login`: `GuardAPI` setzt `u.LoginCheck = h.apiLoginCheck`; Antworten 401 „benutzername oder passwort falsch“, 429 mit `msgAuthWait` und Kopfzeile `Retry-After`, 503 bei `msgAuthDown`; Pflichtwechsel wie heute.

Wächter:
- `TestCredentialChecksCentral`: in `internal/web/*.go` (ohne `_test.go`) kommen `users.VerifyPassword(`, `users.CheckPassword(`, `.Authenticate(`, `.LoginByRFID(`, `.GetByRFID(`, `.GetByIdentifier(`, `h.users.Login(` nur in `auth_check.go` vor; Ausnahmen mit Begründung in einer Liste im Test: `password.go` (`GetByIdentifier` für „Passwort vergessen“, keine Anmeldung), `password_policy.go` (`CheckPassword`: neues Passwort ≠ altes).
- `TestNoBcryptOutsidePolicy` (Paket `users`): `bcrypt.CompareHashAndPassword` nur in `password_policy.go`.

- [ ] **Step 1: Failing tests**

```go
func TestIssueSessionClaims(t *testing.T) {
	// Person, Herkunft innen → Claims amr "pwd", loc "innen", exp ≈ TokenTTL
	// Systembenutzer, Herkunft aussen → exp ≈ TokenTTL (nicht 10 Jahre); innen → ≈ 10 Jahre
}
```

```go
//go:build integration
func TestCheckPasswordBrake(t *testing.T) {
	// Konto "zz-brems" mit Passwort; Anfragen von außen = 127.0.0.1 + XFF "203.0.113.7"
	// 5× falsch von außen → 5. Antwort Msg msgAuthBad; 6. Versuch mit RICHTIGEM Passwort → OK false, Wait > 0, Msg beginnt mit "Zu viele Fehlversuche"
	// derselbe Benutzer von innen (RemoteAddr 10.10.20.5) mit richtigem Passwort → OK (Zonen getrennt)
	// Anmeldung über E-Mail und Benutzername in Großschrift zählen in denselben Zähler (Review Focus 3)
	// unbekanntes Konto "zz-gibtsnicht": 5× → 6. Antwort identisch zu oben (gleicher Text)
	// nach Reset durch richtige Anmeldung von innen: Zähler innen 0
	// genau eine Systemnachricht an Administratoren für das Konto
}

func TestCheckPasswordSenderLimit(t *testing.T) {
	// 20 Fehlversuche über verschiedene unbekannte Konten vom selben Absender → 21. Versuch mit gültigem Konto abgelehnt
	// anderer Absender bleibt frei
}

func TestLoginPathsUseBrake(t *testing.T) {
	// Konto gesperrt (6 Fehlversuche von außen): je Weg mit richtigem Passwort abgelehnt, keine Sitzung (kein pdh_token):
	// POST /login, POST /wartung/anmelden (bei laufender Wartung), POST /override-login (am Systembenutzer),
	// POST /api/v1/users/login (429 + Retry-After), POST /terminal/login {"kind":"password"} (gekoppeltes Terminal),
	// POST Mein Konto „Passwort ändern“ (Passwort unverändert)
}

func TestCheckPasswordDBDown(t *testing.T) {
	// throttle() liefert Fehler (Testspeicher, der immer err zurückgibt) → OK false, Msg msgAuthDown
}
```

```go
func TestCredentialChecksCentral(t *testing.T) { /* siehe Wächter oben */ }
```

- [ ] **Step 2:** Tests → FAIL.
- [ ] **Step 3:** `auth_check.go`, Umbau der Wege, `users`-Hook und `TokenTTL`, `ChangePassword` mit `VerifyPassword`, `h.loginFn` in den Tests durch `h.userLookupFn` ersetzen; `override_error=gebremst` im Kopf.
- [ ] **Step 4:** `go test ./internal/web ./internal/core/users` und `go test -tags integration ./internal/web -run 'CheckPassword|LoginPaths|Maint|Mirror|TerminalLogin'` → PASS.
- [ ] **Step 5:** Handbuch: Kapitel `start` (Anmelden: nach mehreren falschen Passwörtern Wartezeit, innen und außen getrennt) und `admin` (Abschnitt „Schutz der Anmeldung“: Bremse, Hinweis an Administratoren, Prüfung beim Anmelden – laufende Sitzungen bleiben).
- [ ] **Step 6:** Commit `Anmeldung: eine Prüfung für Passwörter auf allen Wegen (0.82.111)`.

---

### Aufgabe 6: Eine Prüfung für Karten und die Namensauswahl am Leitstand

**Files:**
- Modify: `internal/web/auth_check.go`, `internal/web/handler.go:2716-2744` (`LoginRFIDWeb`), `handler.go:4487-4529` (`OverrideLoginRFIDWeb`), `internal/web/terminal_card.go:60-108` (`TerminalCard`), `internal/web/terminal_login.go:116-127` (Kartenarten), `internal/web/global_dashboard_open.go:48-…`, `internal/web/global_dashboard_actor.go` (`boardPickAllowed`, `boardActor`), Vorlagen des Leitstands (Auswahlliste nur, wenn erlaubt), `web/templates/login.gohtml` (Hinweis statt Kartenfeld)
- Test: `internal/web/auth_card_test.go`, `internal/web/auth_card_integration_test.go`, `auth_check_guard_test.go` (erweitert)

**Interfaces:**
- Consumes: `authNetConfig`, `requestOrigin`, `h.throttle()`, `authOutcome` (Aufgaben 2–5); `h.terminalDeviceSession(r)`, `h.deviceByID(ctx, id)` (`terminal_pair_api.go:304`), `h.sessionToken(r)`
- Produces:
  - `func cardPlaceRule(cfg authNetConfig, o requestOrigin, paired bool) (ok bool, why string)`
  - `func (h *Handler) pairedTerminal(r *http.Request) bool` – Geräte-Token **und** Gerät aktiv (`deviceByID`)
  - `func (h *Handler) cardPlaceOK(r *http.Request) (bool, string)`
  - `func (h *Handler) checkCard(r *http.Request, uid, method string) authOutcome` – Ort → Absender gesperrt → `GetByRFID` → unbekannt/inaktiv/Systembenutzer: `FailSender`, `msgCardUnknown` → OK
  - Test-Hook `h.cardLookupFn func(ctx context.Context, uid string) (*users.User, error)` ersetzt `h.loginRFIDFn`
  - Text `msgCardPlace = "Anmeldung mit Karte ist von hier nicht möglich – bitte mit Passwort anmelden."`

`cardPlaceRule` (Tabelle des Entwurfs):
- `cfg.TailnetOnly`: nur `paired && o.Tailnet`; sonst `why = msgCardPlace`.
- sonst `paired` → ok.
- sonst `o.CardNet` → ok (enthält schon „mit Haken nur diese Netze, ohne Haken private Adressen“ aus `classifyOrigin`).
- sonst nein.

Wege: `/login/rfid` (`amr` `card`), `/override-login/rfid` (jetzt mit `authLog`, Verfahren `override-rfid`), `/terminal/card` und `/terminal/login` (Kartenarten; die Grenze je Terminal bleibt zusätzlich), `/global/open`, Leitstand-Aktionen und Fertigmeldung (`boardActor`). `boardPickAllowed` verlangt zusätzlich `cardPlaceOK`. Ist der Ort nicht erlaubt, handelt am Leitstand die angemeldete Person selbst, wenn `boardActorEligible`; sonst Fehler „Bitte anmelden – von hier geht es nicht mit Karte oder Auswahl.“. Die Anmeldeseite zeigt das Kartenfeld nur, wenn `cardPlaceOK`, sonst einen Satz mit dem Grund.

- [ ] **Step 1: Failing tests**

```go
func TestCardPlaceRule(t *testing.T) {
	priv := requestOrigin{Inside: true, CardNet: true}
	out := requestOrigin{}
	tail := requestOrigin{Tailnet: true}
	none, cards, tonly := authNetConfig{}, authNetConfig{Cards: []namedPrefix{{netip.MustParsePrefix("10.10.30.0/24"), "Halle"}}}, authNetConfig{TailnetOnly: true}
	// none:  priv/!paired ok; out/!paired nein; out/paired ok
	// cards: CardNet/!paired ok; requestOrigin{Inside:true}/!paired nein; out/paired ok
	// tonly: tail/paired ok; priv/paired nein; tail/!paired nein; priv/!paired nein
}
```

```go
//go:build integration
func TestCardPaths(t *testing.T) {
	// Karte "ZZ-K1" einer aktiven Person; Anfrage von außen (127.0.0.1 + XFF 203.0.113.7):
	//   POST /login/rfid → kein pdh_token, Text msgCardPlace; POST /global/open → 401 msgCardPlace;
	//   Leitstand-Aktion mit user_id (Namensauswahl) → abgelehnt
	// dieselben Wege von 10.10.20.5 ohne Haken → erlaubt
	// mit Netz "ZZ-Halle" (cards_allowed) 10.10.30.0/24: 10.10.20.5 → abgelehnt, 10.10.30.5 → erlaubt
	// gekoppeltes Terminal (Geräte-Token) von außen → /terminal/card erlaubt
	// TailnetOnly: gekoppeltes Terminal von 10.10.30.5 mit Kopfzeile X-Terminal-Route: tailnet → abgelehnt; von 100.101.1.2 direkt → erlaubt
	// gesperrtes Gerät (deviceByID nicht aktiv) zählt nicht als gekoppelt
	// 20 unbekannte Karten vom selben Absender → 21. (bekannte Karte) abgelehnt
}
```

- [ ] **Step 2:** Tests → FAIL.
- [ ] **Step 3:** Umsetzung; Wächter `TestCredentialChecksCentral` deckt `GetByRFID`/`LoginByRFID` jetzt mit ab (nur `auth_check.go`).
- [ ] **Step 4:** `go test ./internal/web -run 'Card|Credential|GlobalDashboard|Login'` und Integrationstests von Step 1 sowie `-run 'Terminal|Global'` → PASS.
- [ ] **Step 5:** Handbuch: Kapitel `terminal` und `dashboard` (Leitstand: Karte/Auswahl nur an erlaubten Stellen, sonst anmelden), Kapitel `start` (Anmelden mit Karte).
- [ ] **Step 6:** Commit `Anmeldung: Karten und Namensauswahl nur an erlaubten Stellen (0.82.111)`.

---

### Aufgabe 7: Herkunft der Terminals, Schalter „Karten nur über das Tailnet“, „Du kommst gerade aus“

**Files:**
- Modify: `internal/web/terminal_pair_api.go:319-343` (`TerminalDeviceAPI`), `internal/web/network.go` (Daten und Speichern des Schalters), `internal/web/handler.go` (Route), `internal/web/perm_gate.go` (Regel), `web/templates/network.gohtml`, `server_config.gohtml`, `core_settings.gohtml`, Datenstrukturen dieser drei Seiten (`ServerConfigData` u. a.)
- Create: `web/templates/widgets/origin_hint.gohtml`
- Test: `internal/web/auth_tailnet_integration_test.go`, `internal/web/origin_hint_test.go`

**Interfaces:**
- Consumes: `h.requestOrigin(r)`, `keyAuthCardsTailnetOnly`, `h.forgetAuthNets()`, `h.canServerConfig(r)`, `h.setUpdateSetting`
- Produces:
  - `func terminalOriginValue(o requestOrigin) string` → `"tailnet"` (o.Tailnet), `"innen"` (o.Inside), sonst `"aussen"`
  - `type tailnetTerminal struct { Name, Origin string; SeenAt time.Time }`
  - `func (h *Handler) tailnetTerminals(ctx context.Context) (via []tailnetTerminal, other []tailnetTerminal, err error)` – aktive gekoppelte Terminals; `via` = `last_origin = 'tailnet'` und `last_origin_at` höchstens 10 min alt
  - `POST /admin/network/card-mode` (`on` = `1`/`0`) → `h.NetworkCardModeWeb`; Gate `gr(wPost, "system.server_config", "", false, `^/admin/network/card-mode$`)`
  - Feld `Origin string` (Text aus `Label`) in den Daten von Netzwerk, Server-Einstellungen und Core-Einstellungen; Vorlage `{{template "origin_hint" .Origin}}`

Regeln:
- `TerminalDeviceAPI` schreibt bei jeder Statusabfrage `last_origin = terminalOriginValue(h.requestOrigin(r))`, `last_origin_at = now()` – nur die Adresse zählt, `X-Terminal-Route` bleibt nur Anzeige.
- Karte „Anmeldung mit Karte“ auf der Seite Netzwerk: jetziger Stand (eine der drei Zeilen der Entwurfstabelle), Liste der Terminals mit „kommt über Tailnet / Firmennetz / außerhalb“ und Zeitpunkt, Schalter. Einschalten nur mit `canServerConfig` und wenn `via` nicht leer ist, sonst Grund („Noch kein Terminal kommt über das Tailnet. Dafür muss Tailscale auf jedem PDH-Server angemeldet sein.“); die Liste `other` steht davor als Warnung. Ausschalten geht immer (mit Recht). Danach `h.forgetAuthNets()`.

- [ ] **Step 1: Failing tests**

```go
func TestTerminalOriginValue(t *testing.T) {
	// {Tailnet:true} → "tailnet"; {Inside:true} → "innen"; {} → "aussen"
}

func TestOriginHintRendered(t *testing.T) {
	// renderPage für network, server_config, core_settings mit Origin "Firmennetz „Büro“ (10.10.20.5)" → Text "Du kommst gerade aus" und die Herkunft im HTML
}
```

```go
//go:build integration
func TestCardModeSwitch(t *testing.T) {
	// ohne system.server_config: POST /admin/network/card-mode on=1 → 403 (Gate)
	// Admin, kein Terminal aus dem Tailnet → abgelehnt mit Grund, Einstellung bleibt 0
	// Statusabfrage GET /api/terminal/v1/device eines gekoppelten Terminals von 100.101.1.2 → last_origin 'tailnet'
	// Admin: on=1 → gespeichert, authNets().TailnetOnly true; on=0 → aus
	// Statusabfrage von 10.10.30.5 mit X-Terminal-Route: tailnet → last_origin 'innen'
}
```

- [ ] **Step 2:** Tests → FAIL.
- [ ] **Step 3:** Umsetzung; Handbuch-Kapitel `netzwerk` und `terminal`: „So schaltest du Karten nur über das Tailnet“ (Voraussetzung Tailscale auf jedem PDH-Server, Liste prüfen, einschalten; „Du kommst gerade aus“ erklärt).
- [ ] **Step 4:** Tests von Step 1, `go test ./internal/web -run 'Help|I18n|Network|Gate'` → PASS.
- [ ] **Step 5:** Commit `Terminals: Herkunft merken, Karten nur über das Tailnet, „Du kommst gerade aus“ (0.82.111)`.

---

### Aufgabe 8: Abschluss Teil 1 – Version, Änderungsprotokoll, Prüfung

**Files:**
- Modify: `VERSION` (`0.82.111`), `CHANGELOG.md`, `AGENTS.md` (offene Punkte: Teil 1 gebaut, Teile 2–7 offen), `web/i18n/*.json` (fehlende Einträge)

- [ ] **Step 1:** `CHANGELOG.md` neuer Eintrag `## [0.82.111] – <Datum>` mit mindestens: `### Sicherheit` – „Nach mehreren falschen Passwörtern muss man warten; Versuche von außen halten Kolleginnen und Kollegen innen nicht auf.“, „Anmelden mit Karte und die Namensauswahl am Leitstand gehen nur noch im Firmennetz oder an gekoppelten Terminals.“, „Ein Schalter erlaubt Karten nur noch an gekoppelten Terminals über das Tailnet.“; `### Neu` – „Auf der Seite Netzwerk lassen sich Netze als innerhalb markieren und für Karten freigeben, auch mit mehreren Adressbereichen.“, „Die Einstellungsseiten zeigen, von wo du gerade kommst.“; `VERSION` = `0.82.111`.
- [ ] **Step 2:** `go vet ./...`, `go test ./...`, `go test -tags integration ./...` (Git Bash, Labor-Datenbank) → grün bis auf die in AGENTS.md bekannten roten Tests.
- [ ] **Step 3:** Lokal im Browser: Netzwerk (Formular mit Haken, Karte „Anmeldung mit Karte“), Anmeldeseite mit und ohne Kartenfeld, Server- und Core-Einstellungen mit „Du kommst gerade aus“ – Fiori/Fluent, hell/dunkel, 320/390/768/1024/1366 px, kein Überlauf, keine Konsolenfehler.
- [ ] **Step 4:** Commit `Änderungsprotokoll und Handbuch: Anmeldung absichern (0.82.111)`; danach Schlussprüfung (Claude und Codex) und Merge nach AGENTS.md „Prüfung vor jedem Merge“.

---

## Teile 2 bis 7 – Gliederung (je eigener ausgeschriebener Plan vor dem Bau)

### Teil 2 – 0.82.112 Passkeys (Paket 0b), Migration 255
- **Ziel:** Anmelden mit Passkey ohne E-Mail und Passwort; Schalter „Außerhalb nur mit Passkey“ mit Notausgang am Server; Verlust und Widerruf wirken auf Oberfläche und Schnittstelle.
- **Migration 255 `255_passkeys`:** `user_passkeys` (id, user_id, credential_id bytea UNIQUE, public_key, sign_count, aaguid, transports, name, created_at, last_used_at), `passkey_ceremonies` (Herausforderung, Art, Person oder leer, an Browser-Cookie gebunden, 5 min), `passkey_links` (Einmal-Link: SHA-256, user_id, created_by, expires_at 24 h, used_at); `app_settings` `auth_outside_passkey_only` samt Kennung des Servers, auf dem er eingeschaltet wurde (nach Rücksicherung auf einem anderen Server gilt er als aus).
- **Dateien:** `internal/web/passkey.go` (Zeremonien mit `go-webauthn/webauthn`, RP-ID und Ursprung nur aus `PDH_PUBLIC_URL`, `userVerification: required`), `passkey_store.go`, `passkey_web.go` (Mein Konto → Passkeys: höchstens 10, Anlegen/Entfernen mit Passwort oder Passkey, nicht für Systembenutzer, nicht am Terminal), Taste auf `login.gohtml` und Wartungsbildschirm, Server-Einstellungen (Schalter, Liste ohne Passkey, Einmal-Link), Unterbefehl in `cmd/server` zum Ausschalten des Schalters; `THIRD_PARTY_LICENSES.md`.
- **Schnittstellen:** `auth_check.go` bekommt `checkPasskey(r, assertion) authOutcome` (Bremse wie Passwort), `checkPassword` lehnt bei Schalter an und Zone `aussen` ab (nicht bei `viaServer`); Nextcloud-SSO prüft dieselbe Regel; Sitzung trägt `pk` (Passkey-ID), geprüft in `sessionToken`/`webActor` und über `middleware.SetSessionRevokedCheck` (Zwischenspeicher wie `session_revoke.go`) – Entfernen beendet Sitzungen; Netzwerk-Seite und `netAdopt` lehnen Änderungen ab, nach denen kein Netz „innerhalb“ bliebe, solange der Schalter an ist; Name in `PDH_PUBLIC_URL` ändern nur mit Schalter aus, mit Warnung.
- **Abhängigkeiten:** Teil 1 (Zone, Bremse, zentrale Prüfung). Kein neues Recht (Administrator = `system.manage_users` mit Rangprüfung, Schalter = `system.server_config`).

### Teil 3 – 0.82.113 Anmeldung und Connector (Paket 1), Migration 256
- **Ziel:** Adresse `https://<PDH>/mcp` in Claude eintragen, im PDH anmelden und freigeben; Verbindung 90 Tage, widerrufbar; Stufen als einzelne Haken.
- **Migration 256 `256_mcp_connector`:** Recht `mcp.connect` (an alle Rollen mit `mcp.use`, auch je Benutzer/Abteilung wie Migration 237); `mcp_tokens` + `kind` (`key`/`connector`), `client`, `can_write`, `can_setup`, `can_delete` (Rückfüllung `can_write = scope = 'write'`), `passkey_id`, `pw_epoch` (Zeitpunkt des Passworts bei der Freigabe); `mcp_oauth_requests` (kurze Zufallskennung, Browser-Bindung, client_id, redirect_uri, state, code_challenge, resource, gewünschte Haken, 10 min, Obergrenze offener Anfragen), `mcp_oauth_codes` (SHA-256, 60 s, einmal), `mcp_token_pairs` (Zugriffs- und Erneuerungs-Token als SHA-256, Vorgänger, Nachfrist 60 s, höchstens drei nebeneinander), `mcp_connect_windows` (Person, bis – Taste „Mit Claude verbinden“, 15 min); `app_settings` `mcp_connect_enabled`.
- **Dateien:** `mcp_oauth_meta.go` (`/.well-known/oauth-protected-resource[/mcp]`, `/.well-known/oauth-authorization-server`, CIMD-Angaben, `none`), `mcp_oauth_authorize.go` + `web/templates/mcp_oauth_consent.gohtml` (Freigabeseite mit Passwort oder frisch bestätigtem Passkey über `checkPassword`/`checkPasskey`, nie über die Sitzung allein; nicht am Terminal, nicht mit Karten-/Systemsitzung, nicht am Spiegel, nicht in Wartung; `frame-ancestors 'none'`, Sec-Fetch-Site), `mcp_oauth_token.go` (`/oauth/token` mit PKCE S256, Code-Wiederverwendung zieht zurück, Erneuerung mit Diebstahlerkennung, `invalid_grant`; `/oauth/revoke`), `mcp_oauth_store.go`, `mcp_tokens.go` (`mcpAuth` nimmt `pdhmca_…`, prüft Art, Schalter, Rechte `mcp.use`+`mcp.connect`, Konto aktiv, Passwort-Epoche, Passkey vorhanden), `mcp.go` (401 mit `resource_metadata`, `Origin` nur `https://claude.ai`/`https://claude.com`, Version `2025-11-25`, Ergebnis über 150 000 Zeichen gekürzt mit Hinweis), `mcp_registry.go` (`destructiveHint` bei allen; je Werkzeug eigenes Schreibrecht statt pauschal `mcp.write`), `mcp_access.gohtml` (Karte „Mit Claude verbinden“, Art/Programm/Stufe in der Liste, Schalter mit `mcp.admin` überall, gesperrt ohne https in `PDH_PUBLIC_URL`).
- **Schnittstellen:** Rücksprünge fest: `https://claude.ai/api/mcp/auth_callback`, `https://claude.com/api/mcp/auth_callback`, `http://localhost:<Port>/callback`, `http://127.0.0.1:<Port>/callback`; `client_id` = `pdh-claude` oder https-Adresse auf `claude.ai`/`claude.com`, nie abgerufen; ungültige Client-ID/Rücksprung → Fehlerseite, sonst Fehler mit `state` zurück. Benachrichtigung der Person bei neuer Verbindung; Server-Protokoll Bereich `mcp`.
- **Abhängigkeiten:** Teile 1 und 2. Vor dem Merge eigene Sicherheitsprüfung (Claude und Codex); Abnahme mit claude.ai auf 10.10.0.202 durch den Anwender (ggf. Cloudflare-Ausnahme für 160.79.104.0/21).

### Teil 4 – 0.82.114 Vorgänge bearbeiten (Paket 2), Migration 257
- **Ziel:** `work_options`, `work_create`, `work_update`, `work_comment`, `work_action`, `work_finish`, `work_reopen` für Störung, Ticket, Aufgabe – nie mehr als im Web.
- **Migration 257 `257_mcp_work`:** Recht `mcp.work` (an Rollen mit `mcp.write`); Herkunft `mcp` („KI-Zugang“) für Tickets und Störungen zulassen (`internal/core/origin`).
- **Dateien:** `work_guard.go` (Prüfkern aus `appWorkCan` in `app_work.go:186` herausgelöst, App nutzt ihn unverändert), `mcp_work.go` (Werkzeuge), `record_stand.go` (Stand = Prüfwert über alles, was `get_record` zeigt; Prüfen und Schreiben unter Sperre des Vorgangs), Bearbeiten von Titel/Beschreibung/Priorität bzw. Schwere für Tickets und Störungen als Dienst samt Feldern auf der Detailseite, Taste „Wieder öffnen“, Verlauf „über den KI-Zugang (<Name>)“, Schilder/Kachelzeile über `record_origin.go`, Anleitung (`mcpInstructions`) mit dem Satz zu Anweisungen in Daten.
- **Schnittstellen:** Wächter `TestMCPWorkToolsUseWorkGuard`; je Werkzeug Recht `mcp.work` + Haken „Anlegen und ändern“ bzw. Schlüssel „lesen und schreiben“ + Fachrecht am Vorgang (`hasPermRec`), Archivsperre, `request_id`, 10 schreibende Aufrufe je Minute; Abschluss verlangt wie der Assistent Maßnahme, Ursache, Material, Zeit.
- **Abhängigkeiten:** Teil 3 (Haken der Verbindung). Funktioniert auch mit Schreib-Schlüsseln (Änderungsprotokoll).

### Teile 5–7 – 0.82.115 bis 0.82.117 Einrichten (Paket 3 a, b, c), Migration 258 (+259/260 bei Bedarf)
- **Ziel:** feste Liste von Bereichen, die die KI direkt (mit „Zurücknehmen“) ändert oder nur vorschlägt (Tabelle des Entwurfs); nie etwas nach außen auslösen.
- **Migration 258 `258_mcp_setup`:** Recht `mcp.setup` (nur Rollen mit `system.manage_roles`), Tabelle `mcp_setup_changes` (Bereich, Datensatz, vorher/nachher ohne geheime Felder, Stand, 90 Tage, zurückgenommen), neue Arten in `mcp_proposals_kind_check`.
- **Dateien:** `setup_area.go` (Anmeldung eines Bereichs: Name, Felder, Grenzen, Recht, Prüf- und Speicherfunktion aus dem Formular gezogen), `mcp_setup.go` (`setup_areas`, `setup_get`, `setup_change`, `setup_propose`), Liste „Vorher → Nachher“ mit „Zurücknehmen“ auf `/mcp-zugang`, Vorschlagsseiten wie `/ki-vorschlag/{id}`; `io_mappings_create` legt an eingeschalteten Export-Verbindungen nur noch Vorschläge an.
- **Schnitt:** Teil 5 (a) Checklistenvorlagen, Wartungspläne (neu = aus), Kategorien, Rüst-/Stillstandsgründe, Rüsttasten, Meldetexte, Standard-Fristen; Teil 6 (b) Etiketten, Export-Vorlagen und -Zuordnungen, Folien, Leitstände, Startseite/Schnellstart/Menü; Teil 7 (c) nur Vorschläge für Signaturen, Firmenstammdaten, Name/Farben, Benachrichtigungsregeln.
- **Schnittstellen:** Wächter, dass kein Bereich ein geheimes Feld liest oder schreibt; Haken „Einrichten“ unabhängig von „Anlegen und ändern“.
- **Abhängigkeiten:** Teile 3 und 4 (Stand-Prinzip). Vorher als eigene Sicherheitskorrektur (nicht in diesem Plan): Recht am alten Checklisten-Modul `/api/v1/checklists`.

---

## Selbstprüfung

- **Abdeckung Paket 0a:** innen/außen-Funktion (A1, A2), Haken je Netz und mehrere Bereiche (A2, A3), Tailnet und Schalter mit Voraussetzung (A7), Tabelle der Kartenregeln (A6), Leitstand sichtbar/Handeln nur angemeldet (A6), „Du kommst gerade aus“ (A7), Prüfung beim Anmelden + Art/Ort in der Sitzung (A5 `issueSession`), keine Sitzungen ohne Ablauf außerhalb (A5), wer die Haken setzt, Grenzen /8 und /32, keine öffentlichen Bereiche, UniFi/Omada entfernt Haken mit Hinweis (A3), Bremse je Konto getrennt innen/außen, Sperre ohne Verlängerung, unbekannte Konten gleich (A4, A5), Grenze je Absender ohne Cloudflare-Kopfzeile (A1, A4), gemeinsame Zählung + Spiegel im Speicher (A4), Protokoll und Hinweis einmal je Stunde (A4, A5), alle Wege und zentrale Funktion mit Wächter (A5, A6). Freigabeseite → Teil 3 (nutzt `checkPassword`).
- **Abdeckung Pakete 0b–3:** in der Gliederung je Teil; ausgeschriebene Pläne folgen.
- **Typen:** `requestOrigin`, `authNetConfig`, `namedPrefix`, `authOutcome`, `throttleStore`, `originVia` und die Funktionsnamen sind in A1–A7 gleich verwendet.
- **Review Focus:** jede Zeile hat ihren Test (A1 `TestOriginAddr`, A4 `TestAccountKeyNormalizes`/`TestCheckPasswordBrake`, A4 `TestThrottleOnMirrorUsesMemory`, A5 `TestCheckPasswordDBDown`, A2 `TestClassifyOriginDefault` mit `Broken`).
