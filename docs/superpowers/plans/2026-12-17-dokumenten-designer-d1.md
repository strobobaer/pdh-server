# Dokumenten-Designer D1 – Kernmodell und ISO-Kopf, Protokolle als Revision 1 – Bauplan

> **Für ausführende Agenten:** Umsetzung mit superpowers:executing-plans (oder subagent-driven-development),
> Aufgabe für Aufgabe, Test zuerst, je Aufgabe ein lokaler Commit und eine Zwischenprüfung (Abschnitt
> „Zwischenprüfung“). Erst die nächste Aufgabe beginnen, wenn die Abnahme der vorigen grün ist.

**Entwurf:** `docs/superpowers/specs/2026-12-17-formular-designer-design.md` (vom Anwender am 17.12.2026
bestätigt: „Passt, alle Empfehlungen übernehmen“). Arbeitsgebend: Abschnitte 5 (Modell), 6 (ISO-Kopf),
7 (Lebenszyklus), 8.5 (Rechte `forms.*` samt Abbildungstabelle), 10 (Datenmodell), 11 (Sicherheit),
14 (Migration Protokolle), 16 (D1), 20 (Entscheidungen 1–20).

**Ziel von D1:** Ein Dokumentenmodell mit Nummer (`FB-0001`), Revisionen (Entwurf → In Prüfung →
Freigegeben → Ersetzt), unveränderlichen Freigaben mit SHA-256-Fingerabdruck und ISO-Dokumentenkopf. Die
beiden Protokollarten (Wartung, Zeit) werden als Revision 1 „Übernommen“ zu Dokumenten und zeichnen danach
über das neue Modell – strukturgleich wie vorher (Entscheidung 17.12.2026: Byte-Gleichheit entfällt, fpdf ist nicht deterministisch). Die Rechte `forms.*` lösen `protocols.*` ab. **Kein freier
Designer** (der kommt mit D2), nur eine Eigenschaftenliste.

**Technik:** Go, pgx, fpdf (vorhanden), gohtml, keine neue Bibliothek. Kern in `internal/modules/document`
(ohne Web), Zeichner bleibt in `internal/modules/protocol` (erweitert), Web in `internal/web/document_*.go`.

## D1 wird geteilt: D1a und D1b

D1 ist für ein Paket zu groß (Datenmodell, Rechte-Umstellung mit Migration, Revisionslogik, Seiten **und**
Umbau des Zeichners mit Gleichheitsnachweis). Darum zwei Pakete mit je eigener Version, eigenem Merge und
eigenem Verbund-Update:

| Paket | Inhalt | Version | Migration | Branch |
|---|---|---|---|---|
| **D1a** | Modell, Migration, Rechte `forms.*` (Protokolle prüfen ab hier `forms.*`), Revisionen mit Freigabe, Kopf-Daten, Nummernkreis, Seiten „Dokumente“ | **0.82.221 oder nächste freie** Korrekturversion | **359** `359_documents`, **360** `360_forms_permissions` | `feature/dokumente-d1` |
| **D1b** | Zeichner mit Dokumentenkopf, Änderungshistorie, Seitenzahl; Protokolle rendern aus der Revision; Gleichheitsnachweis alt/neu; Rückfallschalter; Vorschau | nächste Korrekturversion nach D1a | keine geplant (falls doch: nächste freie) | `feature/dokumente-d1b` (ab `main` nach Merge von D1a) |

Nach D1a sieht der Betrieb: Seite „Dokumente“ mit FB-0001 „Wartungsprotokoll“ und FB-0002 „Zeitprotokoll“,
Revision 1 „Übernommen“, Rechte „Formulare“. Protokolle zeichnen noch wie bisher. Nach D1b: Protokolle
zeichnen aus der freigegebenen Revision; der ISO-Kopf erscheint, sobald jemand eine Revision 2 mit Kopf
freigibt.

**Arbeitsordner:** `D:\pdh-dok-d1` (git worktree), Branch `feature/dokumente-d1` ab `main` **nach dem Merge
von 0.82.220** (0.82.219 und 0.82.220 sind in Arbeit). D1b im selben Ordner auf neuem Branch nach dem Merge
von D1a.

**Vor dem Merge gegen `main` prüfen** (AGENTS.md „Prüfung vor jedem Merge“): Migrationsnummern 359/360
(358 ist für Fuhrpark Teil 3 reserviert; sind 359/360 inzwischen vergeben, umnummerieren und
`migrations/checksums.txt` neu eintragen), Version (über `main`, nächste Korrekturversion), Dopplungen
(`grep -rn "forms\.\|documents\b\|doc_numbers" internal migrations`).

## Feste Vorgaben

- Alle neuen Tabellen mit `id uuid PRIMARY KEY DEFAULT pdh_uuid_v7()` (`TestUUIDv7Policy` darf keine neue
  Ausnahme bekommen).
- Neue Migrationen eintragen mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.
  Jede Migration zweimal hintereinander ausführbar (`IF NOT EXISTS`, `ON CONFLICT DO NOTHING`).
- Rechte nur über `h.hasPermRec(r, recht, "document", id)` am Dokument; an einem Protokoll weiter die
  Datenabteilungen (`protoHasPerm`, nur mit neuem Rechteschlüssel). Neue Schreibrouten in `gateRules`,
  Löschen nur `h.isAreaAdmin` (Bereichsadministrator `forms.admin`).
- Fehlertexte nur über `database.UserError`/`errText`/`plainErr`; Ablehnungen der Auslöser als
  `database.Refusal` (409 mit Text).
- Kein Freigeben unter Systembenutzer, Leitstand-Besuch, übernommener Sitzung (`protoStandIn` wiederverwenden).
- Spiegel: nur lesen (`mirrorGate`); Wartung: keine Schreibvorgänge; das Anlegen der Dokumente beim Start
  läuft nur am aktiven Server.
- Texte deutsch über `t`, Übersetzungen en, mk, ro, tr; Gestaltung nur aus `tokens.css`, keine
  Vorlagen-Syntax in `web/static/ui/`, Skripttexte über `pdhT`/`pdh-boot`.
- Beide Rahmen (klassisch unverändert, `TestClassicTopbarUnchanged`), jede Seite genau einer Seitenvorlage
  (`pageTemplateDefs`, `TestEveryPageExactlyOneTemplate`, `TestDetailPrintRoutesRegistered`).
- Handbuch und CHANGELOG im selben Paket; `VERSION` und oberster CHANGELOG-Eintrag gleich
  (`TestChangelogMatchesVersion`).
- Tests im Labor: eigene Datenbank im Container `pdh-lab-mssql-postgres-1`, in **Git Bash**:
  ```
  docker exec pdh-lab-mssql-postgres-1 psql -U pdh -d postgres -c "CREATE DATABASE pdh_dok_d1"
  export PDH_TEST_DSN='postgres://pdh:lab-pdh-test@127.0.0.1:54330/pdh_dok_d1?sslmode=disable'
  go test -tags integration -p 1 -timeout 45m ./...
  ```
  Für D1b eine frische Datenbank `pdh_dok_d1b`. Docker Desktop startet nach einem Neustart nicht von selbst.

## Festlegungen beim Planen

Entschieden im Entwurf, hier nur die Umsetzung; Punkte mit **(R)** sind Planungsfestlegungen, die beim
ersten Bericht an den Anwender genannt werden (er kann sie ändern, der Bau hängt nicht daran).

1. **Dokumentarten** sind Programmcode: `protocol.maintenance`, `protocol.time` (Namensraum lässt Platz für
   `label.*`, `slide`, `shift_plan` …). Jede Art hat Formate, Ausgabearten, Quellenverzeichnis,
   Freigabepflicht und Archivpflicht.
2. **Übernahme (R):** Je Protokollart entsteht **ein Firmendokument** (`scope='company'`, `is_default`,
   ohne Abteilung) mit Revision 1 „Übernommen“: Definition = Zeile aus `protocol_templates` (falls
   vorhanden, sonst `protocol.Builtin`), Stand „Freigegeben“, Freigeber „System“ (`released_by` leer,
   `released_name='System'`), Änderungsvermerk „Aus der Protokollierung übernommen“. Nummern: Wartung
   `FB-0001`, Zeit `FB-0002`. Mitgelieferte Dokumente (`scope='builtin'`) als eigene Zeilen kommen erst mit
   D3 (Kopieren); bis dahin ist `protocol.Builtin` die Programmfassung.
3. Das Anlegen geschieht **im Programm beim Start** (`document.EnsureProtocolDocuments`, Sperre per
   `pg_advisory_xact_lock`, `ON CONFLICT DO NOTHING`), nicht in der Migration – der Fingerabdruck wird in Go
   über die kanonische Form gerechnet, die SQL nicht nachbilden kann.
4. **Firmendokumente** (`department_id IS NULL`): lesen und verwenden mit `forms.view` in irgendeiner
   Abteilung (verbindliche Firmenvorlagen sieht jeder Leser, Entwurf 8.5); neue Revision, Prüfen, Freigeben
   **nur mit dem Recht überall**. Technik wie beim Labor: `recordDeptQuery` liefert für ein Dokument ohne
   Abteilung den Platzhalter „keine Abteilung“, damit nur das Recht überall greift.
5. **Rechte-Einschlüsse** in einer Funktion `formsHas` (nicht verteilt): `forms.create` ⇒ `forms.view`;
   `forms.admin` ⇒ alle; ein ausdrückliches Einzelverbot (`user_permissions.granted=false`) gilt vor dem
   Einschluss. `forms.print` ist **nie** eingeschlossen außer durch `forms.admin`.
6. **Alte Rechte:** Ab D1a prüft kein Code mehr `protocols.*`. Die Zeilen bleiben in `permissions`, sind in
   der Rechteliste ausgeblendet und nicht vergebbar (Liste `retiredPerms`); gelöscht werden sie zusammen mit
   dem Rückfallweg in der nächsten Nebenversion (vergibt der Anwender). So bleibt ein Zurückspielen der
   Programmversion ohne Rechteverlust möglich.
7. **Senden** (bisher `protocols.send`): an Empfänger, die aktive PDH-Benutzer sind, mit `forms.create`; an
   jede andere Adresse mit `forms.release` (Entwurf 8.5, Abbildung). Die Regel-Person eines Triggers braucht
   dasselbe je Empfänger.
8. **Drucken** (Entscheidung 18): Druckansicht, Netzwerkdruck und der Knopf „Drucken“ prüfen
   `forms.print`; PDF ansehen und herunterladen (auch ZIP) prüfen `forms.view`. Der heutige Sammelknopf
   „Drucken“ der Protokollliste wird so aufgeteilt, wie er tatsächlich arbeitet (vorher in
   `protocol_pages.go` nachsehen): liefert er eine ZIP-Datei, heißt er künftig „Herunterladen (ZIP)“ mit
   `forms.view`, und „Drucken“ öffnet die Druckansicht mit `forms.print`. Jeder Druck schreibt einen
   Verwendungsvermerk (`document_uses`, `output='print'`).
9. **Vier-Augen** (Entscheidung 6): bei Firmendokumenten und Archivarten (beide Protokollarten) muss der
   Freigeber ≠ letzter Bearbeiter (`edited_by`) und ≠ Einreicher (`submitted_by`) sein. Ausnahme
   „selbst freigegeben“: nur wenn es außer dieser Person keine aktive Person mit `forms.release` oder
   `forms.admin` für das Dokument gibt; Vermerk `self_released`, Meldung an alle mit `forms.admin` überall.
   Eine vom Programm angelegte Revision (`created_by` leer) zählt den Menschen, der sie eingereicht hat.
10. **Prüfer und Freigeber:** zwei Felder im Kopf. „Geprüft“ ist eine eigene, freiwillige Aktion in „In
    Prüfung“ (`forms.release`); fehlt sie, steht beim Freigeben derselbe Mensch als Prüfer und Freigeber.
11. **Unbekannte Platzhalter:** Die Prüfung beim Speichern lehnt Schlüssel ab, die nicht im
    Quellenverzeichnis stehen. Der Zeichner lässt für die Gleichheit von Revision 1 Unbekanntes weiter leer
    (wie heute); „wörtlich stehen lassen“ (Entwurf 11) kommt mit Schema 2 in D2.
12. **Format in D1:** Protokollarten erlauben nur A4 hoch (wie heute). Das Modell trägt das Format schon;
    weitere Formate schaltet D2 frei.
13. **ISO-Kopf in Protokollen (R):** D1b legt beim Start je übernommenem Dokument einmalig einen **Entwurf
    Revision 2** „Dokumentenkopf nach ISO ergänzt“ an (Ersteller „System“, Kopf ISO-Tabelle). Erst wenn
    jemand mit `forms.create` ihn zur Prüfung gibt und jemand mit `forms.release` (überall) freigibt,
    erscheint der Kopf auf neuen Protokollen. Bis dahin zeichnen sie unverändert. Alternative bei
    Widerspruch des Anwenders: keinen Entwurf vorbereiten.
14. **Berichte** merken sich `document_id`, `document_revision` und `pdf_sha256`; eine spätere Revision wirkt
    nie zurück. Protokolle ohne `document_id` (vor D1b erzeugt) zeichnen weiter aus ihrer gespeicherten
    Vorlage (`protocols.template`).
15. **Aufbewahrung:** Freigegebene und ersetzte Revisionen sind nicht löschbar; ein Dokument ist nur
    löschbar, solange es nur Entwürfe hat und kein Protokoll darauf verweist (Fremdschlüssel `RESTRICT`).

## Prüfschwerpunkte

1. **Niemand wird ausgesperrt:** Nach Migration 360 hat jede Person für jede Abteilung genau dann `forms.X`,
   wenn sie vorher das abgebildete `protocols.*`-Recht dort hatte (Rolle und Einzelrecht, Verbote bleiben
   Verbote) – Aufgabe A2.
2. **Unveränderlich:** Kein UPDATE/DELETE an einer freigegebenen oder ersetzten Revision geht durch, auch
   nicht per SQL (Auslöser) – Aufgabe A1/A4.
3. **Genau eine Freigabe:** 20 gleichzeitige Freigaben derselben Revision ergeben eine; nie zwei
   freigegebene Revisionen je Dokument – Aufgabe A4.
4. **Gleichheit:** Revision 1 ist strukturgleich zur mitgelieferten Vorlage (DeepEqual) und zeichnet dieselbe Seitenzahl und PDF-Länge (±64 Byte) wie der alte Weg
   – Aufgabe B3.
5. **Sicht:** Wer ein Protokoll heute sieht, sieht es auch danach; wer es nicht sieht, auch nicht über die
   Dokumentseiten oder die Vorschau mit echten Daten – Aufgaben A6, B5.

## Tempo-Ziele

| Was | Ziel |
|---|---|
| Migration 359/360 auf einer Datenbank mit 10 000 Protokollen (Nachtrag `pdf_sha256`) | unter 30 s |
| Fingerabdruck einer Definition mit 100 Objekten | unter 5 ms |
| Revision freigeben (Transaktion samt Ersetzen) | unter 200 ms |
| Seite „Dokumente“ mit 500 Dokumenten | unter 300 ms Serverzeit |
| Wartungsprotokoll erzeugen über das neue Modell (D1b) | höchstens 10 % langsamer als vorher (Benchmark alt/neu) |
| Zeitprotokoll mit 2000 Buchungen (D1b) | unter 10 s (Entwurf 13) |
| Vorschau mit Beispieldaten (D1b) | unter 1 s |
| Gleichheitsprüfung über 1000 Protokolle (Werkzeug B4) | unter 2 min |

---

# Teil D1a – Modell, Migration, Rechte, Revisionen, Kopf-Daten

### Aufgabe A1: Migration 359 – Tabellen und Auslöser

**Abhängigkeiten:** keine.

**Dateien:** neu `migrations/359_documents.up.sql`; ändern `migrations/checksums.txt`.

**Schritte:**
- [ ] Tabellen anlegen:
  - `documents`: `id`, `kind text NOT NULL`, `name text NOT NULL`, `doc_number text NOT NULL UNIQUE`,
    `scope text NOT NULL CHECK (scope IN ('builtin','company','department','personal'))`,
    `department_id uuid REFERENCES departments(id) ON DELETE RESTRICT`, `owner_id uuid REFERENCES users(id)
    ON DELETE SET NULL`, `base_document_id uuid REFERENCES documents(id) ON DELETE RESTRICT` (für D3),
    `binding boolean NOT NULL DEFAULT false`, `allow_override boolean NOT NULL DEFAULT false`,
    `is_default boolean NOT NULL DEFAULT false`, `current_revision_id uuid` (FK auf
    `document_revisions`, `DEFERRABLE INITIALLY DEFERRED`), `created_at`, `updated_at`.
    Eindeutig `(kind, scope, COALESCE(department_id, '00000000-…'), COALESCE(owner_id, …), lower(name))`;
    höchstens ein `is_default` je `(kind, scope)` bei `scope='company'`. CHECK: `department` ⇒
    `department_id IS NOT NULL`, `personal` ⇒ `owner_id IS NOT NULL`.
  - `document_revisions`: `id`, `document_id uuid NOT NULL REFERENCES documents ON DELETE CASCADE` (Löschen
    der Revisionen nur über das Löschen eines reinen Entwurfsdokuments, siehe Auslöser), `rev int NOT NULL
    CHECK (rev >= 1)`, `state text NOT NULL CHECK (state IN ('draft','review','released','superseded'))`,
    `definition jsonb NOT NULL`, `overlay jsonb` (D3), `fingerprint text` (64 Hex-Zeichen),
    `change_note text NOT NULL DEFAULT ''` mit `CHECK (rev = 1 OR change_note <> '')`, `return_note text`,
    `created_by uuid`, `created_name text NOT NULL`, `created_at`, `edited_by uuid`, `edited_name text`,
    `edited_at`, `submitted_by uuid`, `submitted_name text`, `submitted_at`, `reviewed_by uuid`,
    `reviewed_name text`, `reviewed_at`, `released_by uuid`, `released_name text`, `released_at`,
    `self_released boolean NOT NULL DEFAULT false`, `valid_from date`, `superseded_at`,
    `superseded_by_rev int`. `UNIQUE (document_id, rev)`; Teilindizes: eine Zeile `state='released'` je
    Dokument, eine Zeile `state IN ('draft','review')` je Dokument. CHECK: `released`/`superseded` ⇒
    `fingerprint`, `released_at`, `released_name` gesetzt.
  - `document_uses`: `id`, `document_id uuid NOT NULL REFERENCES documents ON DELETE RESTRICT`,
    `revision int NOT NULL`, `output text NOT NULL CHECK (output IN ('pdf','zpl','dymo','screen','mail','print'))`,
    `by_user uuid`, `by_name text NOT NULL DEFAULT ''`, `at timestamptz NOT NULL DEFAULT now()`,
    `count int NOT NULL DEFAULT 1 CHECK (count > 0)`, `ref_type text`, `ref_id uuid`; Index
    `(document_id, at DESC)`.
  - `doc_numbers`: `series text PRIMARY KEY`, `last int NOT NULL` (Reihe `FB`).
  - `protocols`: Spalten `document_id uuid REFERENCES documents(id) ON DELETE RESTRICT`,
    `document_revision int`, `pdf_sha256 text`.
- [ ] Nachtrag: `UPDATE protocols SET pdf_sha256 = encode(sha256(pdf), 'hex') WHERE pdf IS NOT NULL AND
  pdf_sha256 IS NULL` **vor** dem Erneuern von `pdh_protocol_frozen()` (der alte Auslöser lässt diese
  Spalte zu).
- [ ] `pdh_protocol_frozen()` mit `CREATE OR REPLACE` um `document_id`, `document_revision`, `pdf_sha256`
  erweitern (nach Freigabe unveränderlich; `pdf_sha256` darf nur von NULL auf `encode(sha256(pdf),'hex')`
  gesetzt werden).
- [ ] Auslöser `pdh_document_revision_frozen()` (BEFORE UPDATE OR DELETE): DELETE nur `draft`; aus
  `released` nur nach `superseded` mit gesetztem `superseded_at`/`superseded_by_rev`, alle übrigen Spalten
  unverändert; aus `superseded` gar nichts; aus `review` nur nach `draft` (mit `return_note`) oder nach
  `released` mit unveränderter `definition`/`fingerprint`; `definition` nur in `draft` änderbar. Meldungen
  deutsch mit `ERRCODE = 'P0001'`.
- [ ] Auslöser `pdh_document_frozen()` an `documents`: `kind` und `doc_number` nie ändern; DELETE nur, wenn
  keine Revision außer `draft` existiert.
- [ ] Auslöser `pdh_document_uses_append_only()`: UPDATE und DELETE immer abgelehnt.
- [ ] Datei zweimal ausführbar; mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`
  eintragen.

**Tests** (`internal/modules/document/migration_integration_test.go`, Tag `integration`):
`TestDocumentRevisionFrozen` (UPDATE `definition` an freigegebener Revision, DELETE freigegebener, Ersetzen
mit Zusatzänderung → je P0001; Ersetzen allein geht), `TestDocumentUsesAppendOnly`,
`TestProtocolShaBackfillAndFrozen` (Nachtrag stimmt mit Go-SHA überein; danach Änderung abgelehnt),
`TestMigration359Twice`, `TestOneReleasedOneOpen` (Teilindizes greifen).

**Abnahme:** Migration läuft auf frischer DB und auf einer DB mit Protokollen; Tests grün; `TestUUIDv7Policy`
ohne neue Ausnahme.

### Aufgabe A2: Migration 360 – Rechte `forms.*` und Abbildung

**Abhängigkeiten:** A1.

**Dateien:** neu `migrations/360_forms_permissions.up.sql`; ändern `migrations/checksums.txt`,
`internal/web/rbac_guard.go` (`permCategoryOrder`: „Formulare“ hinter „Protokollierung“; „Protokollierung“
entfällt aus der Anzeige, sobald keine sichtbaren Rechte mehr darin sind).

**Schritte:**
- [ ] Rechte anlegen (Kategorie „Formulare“): `forms.view` „Formulare lesen und verwenden“, `forms.create`
  „Formulare erstellen“, `forms.print` „Formulare drucken“, `forms.release` „Formulare freigeben“,
  `forms.admin` „Formular-Administrator“.
- [ ] Rollen (`role_permissions`, **gleiche `department_id`**, Rolle `bildschirmschoner` ausgenommen):
  | alt | neu |
  |---|---|
  | `protocols.view` | `forms.view` |
  | `protocols.create` | `forms.create` |
  | `protocols.release` | `forms.release` |
  | `protocols.send` | `forms.create` und `forms.release` |
  | `protocols.admin` | `forms.admin` |
  | jedes der fünf alten | zusätzlich `forms.print` (Entscheidung 19: wer `forms.view` bekommt, bekommt `forms.print`) |
  Rolle `admin`: alle fünf überall.
  `labels.design`, `terminal.slides.edit`, `printers.use` werden in D1 **nicht** abgebildet (erst D5/D6).
- [ ] Einzelrechte (`user_permissions`, mit `department_id`): Technik wie Migration 320 – je Person und
  Abteilungsebene das **wirksame** alte Recht nachrechnen (Einzelverbot vor Rolle, Einzelrecht vor Rolle),
  daraus das wirksame neue Recht bilden (`neu = ODER über alle alten, die darauf abbilden`), mit dem Ergebnis
  allein aus der Rolle vergleichen und **nur Abweichungen** eintragen (`granted=true` oder `false`).
  Beispiel: Rolle hat `protocols.create`, Person hat `protocols.send` verboten → `forms.create` ja (aus
  create), `forms.release` nur, wenn die Person es auf anderem Weg hatte.
- [ ] Zweimal ausführbar (`ON CONFLICT DO NOTHING`, Einzelrechte nur, wo noch keine Zeile für das neue Recht
  besteht).

**Tests** (`internal/web/forms_perm_migration_integration_test.go`): Matrix mit Rollen admin, manager,
asset_manager, meister, techniker (mit `protocols.view/create` in Abteilung A), bildschirmschoner; Personen
mit Einzelrecht, Einzelverbot, Einzelrecht in Abteilung B: für **jede** Person × Abteilung × neues Recht
gilt „neu wirksam == aus alten abgeleitet“. `TestFormsPrintForEveryViewer`, `TestBildschirmschonerUntouched`,
`TestMigration360Twice`.

**Abnahme:** Matrix grün; Rechteseite zeigt Kategorie „Formulare“ mit fünf Rechten.

### Aufgabe A3: Paket `document` – Modell, Abwärtslesen, Fingerabdruck, Prüfung

**Abhängigkeiten:** keine (parallel zu A1/A2 möglich, Commit danach).

**Dateien:** neu `internal/modules/document/{kind,model,legacy,canonical,validate,sources,number}.go` mit
Tests `*_test.go`.

**Erzeugt:**
```go
type Kind string // "protocol.maintenance", "protocol.time"
type KindInfo struct {
    Label string; Formats []Format; Outputs []string
    ReleaseRequired, ArchiveRequired bool
    Sources Catalog // Positivliste der Variablen, Tabellen, Bilder, Fotos
    Protocol protocol.Kind
}
func Info(k Kind) (KindInfo, bool); func Kinds() []Kind
type Format struct{ Size string /*A4*/; Orientation string /*P,L*/; W, H float64 }
type HeaderSpec struct{ Style string /*iso, compact, off*/; Fields []string } // Entwurf Abschnitt 6
type Master struct{ Key string; Margin, HeaderH, FooterH float64; Header, Footer []protocol.Element }
type Page struct{ Master string; Body []protocol.Element }
type Definition struct{
    Schema int; Format Format; Outputs []string; Header HeaderSpec
    Masters []Master; Pages []Page; Locked []string /* D3 */
}
func FromProtocolTemplate(t protocol.Template) Definition
func (d Definition) ProtocolTemplate(key string, k protocol.Kind, name string) (protocol.Template, error)
func Canonical(d Definition) ([]byte, error)   // json.Marshal des typisierten Werts, \u0000 entfernt
func Fingerprint(d Definition) (string, error) // SHA-256 hex über Canonical
func Decode(raw []byte) (Definition, error)    // DisallowUnknownFields; liest auch das alte Template-JSON
func Validate(k Kind, d Definition) []Problem  // Problem{Path, Text}
func FormatNumber(pattern string, n int) (string, error) // "FB-{0000}" → FB-0001; Muster nur aus Präfix + {0…0}
```
**Schritte:**
- [ ] `Decode` erkennt das alte Protokoll-`Template` (Schlüssel `header`/`body`/`footer` statt `masters`)
  und wandelt es mit `FromProtocolTemplate` (ein Master „standard“, eine Seite, A4 hoch, Kopf `off`).
- [ ] Quellenverzeichnis der zwei Arten: alle Schlüssel, die `internal/web/protocol_build.go` in
  `protocol.Data` schreibt (Felder, Tabellen samt Spalten, Bilder, Fotos), dazu die Stempelfelder
  (`number_line`, `release_line`, `page`, `pages`) und – für D1b – die Kopf-Felder (`doc_number`,
  `doc_rev`, `doc_state`, `doc_created`, `doc_reviewed`, `doc_released`, `doc_valid_from`, `doc_scope`).
  Je Eintrag Typ, Beschriftung, nötige Sicht (Text).
- [ ] `Validate`: Objekttypen nur aus der Positivliste (D1a: die neun vorhandenen), Objekte innerhalb der
  Seite, Platzhalter und `Source`/`Field`/`When` nur aus dem Verzeichnis, Format und Ausgabeart der Art
  erlaubt, höchstens 500 Objekte, Texte höchstens 20 000 Zeichen.

**Tests:** `TestLegacyRoundTrip` (für beide `protocol.Builtin`: `ProtocolTemplate(FromProtocolTemplate(t))`
ist gleich `t`, auch nach JSON hin und zurück), `TestFingerprintStable` (zweimal dekodieren und kodieren,
Schlüsselreihenfolge in `jsonb` vertauscht → gleicher Wert; eine Zahl geändert → anderer Wert),
`TestDecodeRejectsUnknownFields`, `TestValidateBuiltinsClean`, `TestValidateRejects` (fremder Typ, Objekt
außerhalb, `{gibtsnicht}`, unbekannte Tabelle, A3 bei Protokoll), `TestCatalogCoversBuiltData` (Daten aus
einem Prüf-Auftrag bzw. einer Prüf-Zeitbuchung: jeder Schlüssel steht im Verzeichnis), `TestFormatNumber`,
`BenchmarkFingerprint100Objects` (< 5 ms).

**Abnahme:** `go test ./internal/modules/document` grün, `go vet` sauber.

### Aufgabe A4: Speicher und Revisionslogik

**Abhängigkeiten:** A1, A3.

**Dateien:** neu `internal/modules/document/{store,revision,header,ensure}.go`,
`store_integration_test.go`.

**Erzeugt:**
```go
type Document struct{ ID, Kind, Name, Number, Scope, DepartmentID, OwnerID string; IsDefault, Binding bool; Current *Revision }
type Revision struct{ ID, DocumentID string; Rev int; State string; Def Definition; Fingerprint, ChangeNote, ReturnNote string
    CreatedBy, CreatedName, EditedBy, EditedName, SubmittedBy, SubmittedName, ReviewedBy, ReviewedName, ReleasedBy, ReleasedName string
    CreatedAt, EditedAt time.Time; SubmittedAt, ReviewedAt, ReleasedAt, SupersededAt *time.Time; SelfReleased bool; ValidFrom *time.Time }
type Actor struct{ ID, Name string } // leer = System
type Store struct{ DB *pgxpool.Pool }
func (s Store) Create(ctx, tx, d *Document, def Definition, a Actor) error        // Nummer aus doc_numbers, Revision 1 als Entwurf
func (s Store) Get / List(ctx, Filter) / Revisions(ctx, docID) / Revision(ctx, docID, rev)
func (s Store) NewRevision(ctx, tx, docID string, note string, a Actor) (*Revision, error) // aus der freigegebenen, ErrOpenRevision wenn schon eine offen
func (s Store) SaveDraft(ctx, tx, revID string, def Definition, edited time.Time, a Actor) error // bedingt auf state='draft' und edited_at (sonst ErrStale)
func (s Store) Submit / Return(note) / MarkReviewed / Release(ctx, tx, revID string, a Actor, self bool) error
func (s Store) DeleteDraft(ctx, tx, revID string) error
func (s Store) History(ctx, docID string, uptoRev int) ([]HistoryEntry, error)
func (s Store) RecordUse(ctx, q, use Use) error
func HeaderData(d *Document, r *Revision, h []HistoryEntry, pattern Settings) map[string]string // Kopf-Felder
func EnsureProtocolDocuments(ctx, db, now) error // Festlegung 2/3
```
**Schritte:**
- [ ] `Release`: in einer Transaktion `SELECT … FOR UPDATE` auf `documents`, Revision muss `review` sein,
  Fingerabdruck neu rechnen und mit dem beim Einreichen gespeicherten vergleichen (sonst Fehler), alte
  freigegebene auf `superseded`, neue auf `released`, `current_revision_id` setzen, `valid_from` = Tag der
  Freigabe in Firmenzeit (`localDate`).
- [ ] `Submit` friert ein: Fingerabdruck rechnen und speichern, Prüfung `Validate` muss leer sein.
- [ ] Nummernvergabe `INSERT … ON CONFLICT (series) DO UPDATE SET last = last + 1 RETURNING last` (wie
  `protocol_numbers`), Muster aus `app_settings` `forms.number_pattern` (Vorgabe `FB-{0000}`).
- [ ] `EnsureProtocolDocuments`: je Protokollart, falls es kein Firmendokument dieser Art gibt: anlegen,
  Revision 1 mit Definition aus `protocol_templates` bzw. `protocol.Builtin`, direkt als „Freigegeben“ von
  „System“ (Sonderweg nur hier, eigener Test), Reihenfolge Wartung vor Zeit (FB-0001, FB-0002 auf frischer
  Datenbank).

**Tests:** `TestRevisionLifecycle` (Entwurf → Prüfung → zurück mit Grund → Prüfung → freigegeben; neue
Revision 2 mit Pflichtvermerk; Freigabe ersetzt 1), `TestReleaseRace` (20 Goroutinen, eine gewinnt, die
anderen `ErrNotReview`), `TestSaveDraftStale`, `TestNumbersParallel` (50 Dokumente parallel, keine Doppelung),
`TestEnsureProtocolDocumentsTwice` (zweimal und parallel: genau zwei Dokumente, FB-0001 Wartung),
`TestHistoryUptoRev`, `TestFingerprintMismatchRefused` (Definition per SQL im Entwurf geändert nach Einreichen
geht nicht; per SQL in `review` geändert → Auslöser lehnt ab), `BenchmarkRelease` (< 200 ms).

**Abnahme:** grün im Labor; kein Schreibweg ohne Transaktion.

### Aufgabe A5: Rechte im Web – `forms.*`, Dokument als Datensatz, Protokolle umstellen

**Abhängigkeiten:** A2, A4.

**Dateien:** neu `internal/web/forms_rights.go`, `forms_rights_test.go`; ändern `perm_gate.go`
(`recordDeptQuery` Typ `document`, `areaAdminPerm`, `gateRules`), `protocol_access.go`,
`protocol_actions.go`, `protocol_pages.go`, `protocol_jobs.go`, `protocol_rules.go`, `nav.go`, `ribbon.go`,
`perm_gate_test.go`, `protocol_integration_test.go`, Rechteseite (Ausblenden von `retiredPerms`).

**Erzeugt:**
```go
const docRef = "document" // vorher prüfen: record_links.go nutzt "document" als Ereignisart – kein Zusammenstoß mit refType
const (permFormsView = "forms.view"; permFormsCreate = "forms.create"; permFormsPrint = "forms.print"
       permFormsRelease = "forms.release"; permFormsAdmin = "forms.admin")
func (h *Handler) formsHas(r *http.Request, perm, docID string) bool      // Einschlüsse nach Festlegung 5, hasPermRec am Dokument
func (h *Handler) formsHasAll(r *http.Request, perm string) bool          // Recht überall (Firmendokument, Einstellungen)
func (h *Handler) docCan(r *http.Request, d *document.Document, action string) (bool, string /*Grund*/)
// action: view, use, edit, submit, review, release, delete, print, settings
var retiredPerms = []string{"protocols.view","protocols.create","protocols.release","protocols.send","protocols.admin"}
```
**Schritte:**
- [ ] `recordDeptQuery("document")`: eigene Abteilung, ohne Abteilung der Platzhalter „keine Abteilung“
  (Festlegung 4), bei `personal` zusätzlich nur die Eigentümerin (in `docCan`).
- [ ] Alle `protocols.*`-Prüfungen auf `forms.*` umstellen: view → `forms.view`, create/regenerate/new-version
  → `forms.create`, release → `forms.release`, admin (Löschen, Automatik, Zeitplan, Trigger) → `forms.admin`,
  send → Festlegung 7, Drucken → Festlegung 8. `gateRules`-Zeilen 505–508 umschreiben.
- [ ] Rechteseite: `retiredPerms` nicht anzeigen und nicht vergebbar (Server lehnt ab).

**Tests:** `TestDocumentRightsPerKind` (Wächter: für jede `document.Kinds()` liefert die Rechtetabelle der
Art genau `forms.view/create/print/release/admin`; Tabelle „Tätigkeit × Recht“ aus Entwurf 8.5 als
Testtabelle, jede Zeile gegen `docCan`), `TestNoRetiredPermChecks` (Quelltext von `internal/` ohne Tests
und ohne `retiredPerms`-Definition enthält kein `"protocols.view|create|release|send|admin"`),
`TestFormsImplications` (create ⇒ view, admin ⇒ alle, Einzelverbot schlägt Einschluss, print nie
eingeschlossen außer admin), `TestCompanyDocNeedsEverywhere`, `TestProtocolSendInternalExternal`,
bestehende Protokolltests mit neuen Rechten grün (`protocol_integration_test.go` angepasst), Gate-Tests.

**Abnahme:** Bestehende Protokoll-Abläufe (erstellen, freigeben, senden, Regeln) mit einer Prüf-Rolle, die
nur die abgebildeten Rechte hat, unverändert möglich.

### Aufgabe A6: Seiten „Dokumente“, Detail mit Revisionen, Eigenschaftenliste, Einstellungen

**Abhängigkeiten:** A4, A5.

**Dateien:** neu `internal/web/document_pages.go`, `document_actions.go`, `document_settings.go`,
`web/templates/documents.gohtml`, `document_detail.gohtml`, `document_settings.gohtml`, Tests; ändern
`handler.go` (Routen), `page_templates.go`, `nav.go`, `nav_areas.go`, `ribbon.go`, `settings_tree.go`
(Einstellblatt), `cmd/server/main.go` (Aufruf `EnsureProtocolDocuments` beim Start, nicht am Spiegel).

**Erzeugt (Routen):**
| Route | Recht | Seitenvorlage |
|---|---|---|
| `GET /documents` (Filter Art, Stand, Ebene) | `forms.view` irgendwo | Liste |
| `GET /documents/{id}` | `forms.view` am Dokument | Detail |
| `POST /documents/{id}/revisions` (neue Revision, Pflichtvermerk) | `forms.create` am Dokument | – |
| `POST /documents/{id}/revisions/{rev}` (Eigenschaften speichern) | `forms.create`, nur Entwurf | – |
| `POST …/{rev}/submit`, `…/return` (Grund Pflicht), `…/reviewed`, `…/release` | create bzw. release | – |
| `POST …/{rev}/delete` (nur Entwurf) | `forms.create` als Ersteller oder `forms.admin` | – |
| `GET/POST /documents/settings` (Nummernmuster, Kopf-Vorgaben) | `forms.admin` überall | Einstellungen |

**Schritte:**
- [ ] Liste: Nummer, Name, Art, Ebene, Stand, Revision, gültig ab; Menüband-Gruppe „Dokument“ (neuer
  Rahmen) bzw. Knöpfe auf der Seite (klassisch); graue Knöpfe mit Grund aus `docCan`.
- [ ] Detail: Kopf (Nummer, Name, Art, Ebene, Abteilung), Revisionsliste (Rev., Stand, Ersteller, Prüfer,
  Freigeber mit Datum, „selbst freigegeben“, Änderungsvermerk, Fingerabdruck gekürzt mit voller Anzeige
  im `title`), Eigenschaftenliste der offenen Revision: Name, Format (nur erlaubte), Dokumentenkopf
  (ISO-Tabelle / kompakt / aus), Kopf-Felder ein/aus (feste Reihenfolge aus Entwurf 6), Änderungsvermerk;
  Definition als nur lesbare, aufklappbare JSON-Ansicht. Verwendungen (letzte 50 aus `document_uses`).
- [ ] Einstellungen: Nummernmuster (`FB-{0000}`, nur Präfix aus Großbuchstaben/Ziffern/Bindestrich und
  3–6 Nullen), Vorgabe-Darstellung des Kopfs; Einstellbaum › „Formulare“.
- [ ] Menüeintrag Verwaltung › „Dokumente & Formblätter“ (kein neuer Bereich der Seitenleiste, daher kein
  `bereich.*`-Recht); Verweis aus der Protokollliste („Vorlage: FB-0001 Rev. 1“).
- [ ] Am Spiegel alle Knöpfe grau „nur lesen“; Freigeben nicht unter Systembenutzer/Leitstand.

**Tests:** `document_pages_integration_test.go`: Leser sieht Firmendokument, kann nichts ändern; Ersteller
mit `forms.create` nur in Abteilung A kann Firmendokument nicht ändern (403), eigenes Abteilungsdokument
schon (Anlegen eines Abteilungsdokuments in D1 nur über Test-Hilfe, Seite kommt mit D3); Freigabe durch
denselben Bearbeiter abgelehnt, mit zweiter Person geht es; Selbstfreigabe nur ohne weiteren Freigeber mit
Vermerk und Meldung; Spiegel lehnt ab; Seitenvorlagen-Tests; `TestDocumentPagesNoInlineColors`.

**Abnahme:** lokal gerendert in beiden Rahmen, Fiori/Fluent, hell/dunkel, 390/1366 px ohne Überlauf und
Konsolenfehler.

### Aufgabe A7: Handbuch, Änderungsprotokoll, Übersetzungen, Version (D1a)

**Abhängigkeiten:** A6.

**Dateien:** `web/templates/help.gohtml` (neues Kapitel `dokumente` „Dokumente und Formblätter“ mit
`data-pages="documents document-detail document-settings"`; Kapitel `protokolle`: Rechte-Namen auf
„Formulare …“ ändern, Verweis auf `dokumente`; Kapitel „Administration“), `internal/web/help.go`
(`helpChapterIDs`), `CHANGELOG.md`, `VERSION`, `web/i18n/{en,mk,ro,tr}.json`, `AGENTS.md` (neuer Punkt in der
Liste offener Punkte).

**Schritte:**
- [ ] „So geht's“: neue Revision anlegen, Eigenschaften ändern, zur Prüfung geben, zurückgeben, freigeben;
  was „Ersetzt“ heißt; Vier-Augen und „selbst freigegeben“; welches Recht was darf (Tabelle aus 8.5 in
  Anwendersprache, nur was es in D1 schon gibt).
- [ ] CHANGELOG `## [0.82.221] – JJJJ-MM-TT` (oder nächste freie): `### Neu` (Dokumente mit Nummer und
  Revisionen, Freigabe), `### Sicherheit` (Rechte „Formulare“ ersetzen die Protokoll-Rechte, Inhaber
  behalten ihre Möglichkeiten; neues Recht „Formulare drucken“ zunächst für alle Leser).
- [ ] `go test ./internal/web -run "TestHelp|TestChangelog|TestI18n|TestColor|TestUI|TestEveryPage"` grün.

### Aufgabe A8: Prüfung, Merge, Testverbund (D1a)

**Abhängigkeiten:** A1–A7.

- [ ] `go vet ./...`, `go vet -tags integration ./...`, `go test -timeout 45m ./...`,
  `go test -tags integration -p 1 -timeout 45m ./...` (Git Bash, `pdh_dok_d1`; bekannte rote Tests aus
  AGENTS.md Punkt 98/102 nennen, nicht beheben).
- [ ] Schlussprüfung durch Claude und Codex (Diff in den Auftrag, Modell `gpt-6.2-sol`), Befunde beheben,
  nachprüfen.
- [ ] Prüfung vor dem Merge (Migrationsnummern, Version, Dopplungen), Merge per Dauerfreigabe,
  Verbund-Update, am Testverbund: Migration 359/360 da, `SELECT key FROM permissions WHERE key LIKE
  'forms.%'` fünf Zeilen, je Rolle Vergleich alt/neu per SQL, FB-0001/FB-0002 vorhanden; Browserprüfung mit
  Prüfkonto (Dokumente, Detail, Einstellungen, Protokoll erstellen/freigeben mit den neuen Rechten; 390–1366 px,
  beide Rahmen, Fiori/Fluent, hell/dunkel), Prüfkonto wieder sperren, Testdaten entfernen.
- [ ] 10.10.0.202 nicht anfassen (Anwender, mit Sicherung).

---

# Teil D1b – Ausgabe mit ISO-Kopf, Protokolle aus der Revision, Gleichheitsnachweis

### Aufgabe B1: Zeichner erweitern – Kopf, Historie, Seitenzahl, Datum, Wasserzeichen

**Abhängigkeiten:** D1a auf `main`.

**Dateien:** ändern `internal/modules/protocol/{template,render}.go`, `render_test.go`; neu
`internal/modules/protocol/render_doc.go`.

**Erzeugt:**
```go
const (ElDocHeader = "docheader"; ElHistory = "history"; ElPageNumber = "pagenumber"; ElDate = "date")
type DocStamp struct {
    Number string; Rev int; State string // draft, review, released, superseded
    CreatedBy, ReviewedBy, ReleasedBy string; CreatedAt, ReviewedAt, ReleasedAt, ValidFrom *time.Time
    SelfReleased bool; Scope string; HeaderStyle string /*iso, compact*/; Fields []string
    History []HistoryLine // Rev, Datum, Autor, Vermerk – nur bis zur verwendeten Revision
}
type Stamp struct{ /* vorhanden */ ; Doc *DocStamp; Watermark string /* leer = "Entwurf" wie bisher */ }
```
**Schritte:**
- [ ] `docheader` zeichnet die ISO-Rahmentabelle (Logo | Titel | Formblatt-Nr./Rev./Datum, darunter
  Ersteller | Prüfer | Freigeber mit Datum) oder die kompakte Zeile „Formblatt FB-0001 Rev. 2 · Bericht
  WP-2027-0001 · Seite x von y“; nur eingeschaltete Felder; Stand „Entwurf/In Prüfung/Ersetzt“ zusätzlich
  als Wasserzeichen.
- [ ] `history` als Tabelle (wächst, bricht um wie `table`), `pagenumber` „Seite {page} von {pages}“,
  `date` mit Format aus der Positivliste.
- [ ] **Unveränderter Pfad:** Ohne die neuen Typen und mit `Doc == nil` laufen exakt dieselben fpdf-Aufrufe
  wie vorher (keine Änderung an vorhandenen Zweigen außer Verzweigungen auf die neuen Typen).
- [ ] Erzeugungszeit einstellbar für Tests (`RenderOptions{CreationDate time.Time}`, Vorgabe wie bisher).

**Tests:** `TestDocHeaderIsoAndCompact` (Text im PDF über `pdftotext`-freie Prüfung: fpdf-Ausgabe
unkomprimiert im Test, Zeichenketten suchen), `TestHistoryPaginates` (60 Revisionen → Umbruch mit
Kopfzeile), `TestWatermarkPerState`, `TestHostileHeader` (Emoji, 500 Zeichen im Namen),
`TestLegacyPathUntouched` (Vorher-Datei: vor der Änderung erzeugte Referenz-PDFs mit fester Zeit unter
`testdata/legacy_*.pdf` einchecken – **in einem eigenen Commit vor jeder Änderung am Zeichner** – und Byte
für Byte vergleichen).

**Abnahme:** Strukturvergleich und Seitenzahl/Länge unverändert (`TestProtocolRenderEqualViaDocument`); neue Typen sichtbar. Referenz-PDFs und `dokvergleich` entfallen.

### Aufgabe B2: Protokolle rendern aus der freigegebenen Revision

**Abhängigkeiten:** B1.

**Dateien:** neu `internal/modules/document/render.go`; ändern `internal/web/protocol_generate.go`,
`protocol_jobs.go`, `protocol_actions.go`, `protocol_pages.go`, `internal/modules/protocol/store.go`
(Felder `DocumentID`, `DocumentRevision`, `PDFSHA256`).

**Erzeugt:**
```go
func Render(d Definition, data protocol.Data, s protocol.Stamp, doc *protocol.DocStamp) ([]byte, error)
func (s Store) Effective(ctx, kind Kind) (*Document, *Revision, error) // D1: das Firmendokument is_default der Art (Ebenen mit D3)
```
**Schritte:**
- [ ] Erzeugen eines Protokolls: `Effective(kind)` lesen, Fingerabdruck prüfen, `ProtocolTemplate()` als
  Momentaufnahme in `protocols.template` speichern (wie bisher), dazu `document_id`/`document_revision`.
- [ ] Zeichnen: hat das Protokoll `document_id`, über `document.Render` mit `DocStamp` aus der verwendeten
  Revision (unveränderlich, daher jederzeit gleich); sonst alter Weg aus der Momentaufnahme.
- [ ] Freigabe eines Protokolls setzt `pdf_sha256`.
- [ ] `protocol.Store.Template()` (überschreibt heute `protocol_templates` mit der Programmfassung) wird
  nicht mehr für die Erzeugung benutzt; `protocol_templates` bleibt bis zur Bereinigung (nächste
  Nebenversion) unverändert stehen.

**Tests:** Abschluss einer Wartung erzeugt Protokoll mit `document_id` = FB-0001, `document_revision` = 1;
Revision 2 freigegeben → neue Protokolle Rev. 2, alte Entwürfe behalten Rev. 1 bis „neu erzeugen“;
freigegebene Protokolle unverändert; `pdf_sha256` = SHA-256 des PDF; Zeitprotokoll ebenso; Regel-Lauf
(Zeitplan) nimmt die geltende Revision.

### Aufgabe B3: Gleichheitsnachweis alt/neu in Tests

**Abhängigkeiten:** B2.

**Dateien:** neu `internal/web/protocol_equality_integration_test.go`,
`internal/modules/document/equality_test.go`.

**Schritte:**
- [ ] Datensätze: kurzer Auftrag; 200 Checklistenzeilen; Text mit 10 000 Zeichen ohne Leerzeichen, Emoji,
  kyrillisch/türkisch; Fotos, fehlendes Foto, beschädigtes Bild; leere Tabellen; Zeitprotokoll mit 2000
  Buchungen, Gruppen, Summen, „Auszug“; Entwurf und freigegeben, selbst freigegeben, Fassung 2.
- [ ] Je Datensatz: alter Weg `protocol.Render(Builtin)` und neuer Weg `document.Render(Revision 1)` mit
  gleicher fester Erzeugungszeit → strukturgleich mit gleicher Seitenzahl und PDF-Länge (±64 Byte). Bei Abweichung schreibt der Test beide PDFs
  nach `t.TempDir()` und nennt die erste abweichende Stelle.
- [ ] Zusätzlich Bildvergleich als zweite Absicherung, wenn `pdftoppm` vorhanden ist (sonst übersprungen mit
  Hinweis): je Seite PNG mit 100 dpi, Pixel gleich.
- [ ] `BenchmarkRenderMaintenanceOldNew`, `BenchmarkRenderTime2000` (Tempo-Ziele).

**Abnahme:** alle Vergleiche gleich; Benchmarks im Ziel.

### Aufgabe B4: Werkzeug „Gleichheitsprüfung am Bestand“

**Abhängigkeiten:** B3.

**Entfällt (Entscheidung 17.12.2026):** `deploy/lab/dokvergleich` – ohne Byte-Gleichheit kein Vergleichswerkzeug.

**Schritte:**
- [ ] Liest in einer **nur lesenden Transaktion** (`SET TRANSACTION READ ONLY`) alle Protokolle, zeichnet
  jedes aus seiner Momentaufnahme neu (alter Weg und neuer Weg über die gewandelte Definition) und vergleicht
  mit dem gespeicherten PDF nach Entfernen von `/CreationDate` und `/ID`. Ergebnis je Protokoll: gleich,
  abweichend (Seite, Stelle), Bild fehlt (Datei nicht mehr da – kein Fehler des Zeichners).
- [ ] Aufruf im Labor `go run ./deploy/lab/dokvergleich -dsn "$PDH_TEST_DSN"`; am Testverbund als Binärdatei
  am aktiven Server unter `sudo -n -u postgres` über den Unix-Socket, nur lesend. **Nie auf 10.10.0.202.**

**Abnahme:** Labor und Testverbund ohne „abweichend“ (Tempo: 1000 Protokolle unter 2 min); Ergebnis in den
Prüfbericht.

### Aufgabe B5: Vorschau, ISO-Kopf-Entwurf, Rückfallschalter

**Abhängigkeiten:** B2.

**Dateien:** ändern `internal/web/document_pages.go`, `document_actions.go`, `core_settings.go` (Abschnitt
Protokolle), `internal/modules/document/ensure.go`; Vorlagen.

**Erzeugt:**
| Route | Recht | Seitenvorlage |
|---|---|---|
| `GET /documents/{id}/revisions/{rev}/preview.pdf` (Beispieldaten, Wasserzeichen nach Stand) | `forms.view` am Dokument | Druck |
| `GET …/preview.pdf?protokoll=<id>` (echte Daten) | zusätzlich Sicht auf das Protokoll (`protoCanView`) | Druck |

**Schritte:**
- [ ] Beispieldaten je Art im Code (`document.SampleData(kind)`), ohne echte Namen.
- [ ] Festlegung 13: Entwurf Revision 2 mit ISO-Kopf je übernommenem Dokument einmalig anlegen (nur, wenn
  es noch keine Revision 2 gibt; Kennzeichen in `app_settings`, damit ein gelöschter Entwurf nicht wiederkommt).
- [ ] **Rückfallschalter** in den Core-Einstellungen › Protokolle: „Protokolle auf dem bisherigen Weg
  zeichnen“ (`app_settings` `forms.fallback.protocols`, nur `forms.admin` überall). An: neue Entwürfe ohne
  `document_id`, alter Zeichner, Momentaufnahme aus `protocol.Builtin`; freigegebene PDFs bleiben, wie sie
  sind. Der Schalter und der alte Weg entfallen mit der nächsten Nebenversion (in AGENTS.md vermerken).

**Tests:** Vorschau ohne Sicht auf das gewählte Protokoll 403/404 gleich wie unbekannt; Vorschau-Wasserzeichen
je Stand; Schalter an/aus mit Abschluss einer Wartung; Entwurf Rev. 2 nur einmal, auch nach Löschen nicht
erneut; Vorschau mit Beispieldaten unter 1 s.

### Aufgabe B6: Handbuch, Skizze, Änderungsprotokoll, Version (D1b)

**Abhängigkeiten:** B5.

**Dateien:** `help.gohtml` (Kapitel `dokumente` ergänzen: ISO-Kopf, Revision 2 freigeben, Vorschau,
Rückfallschalter; Kapitel `protokolle`: „Formblatt FB-… Rev. …“ im Kopf), `widgets/help_figures.gohtml`
(Skizze `hb-fig-dokkopf`: ISO-Tabellenkopf und kompakte Zeile), `CHANGELOG.md`, `VERSION`, Übersetzungen,
`AGENTS.md`.

- [ ] CHANGELOG `### Neu` (Dokumentenkopf nach ISO, Vorschau), `### Geändert` (Protokolle zeichnen aus der
  freigegebenen Revision; Aussehen unverändert, bis Revision 2 freigegeben ist).
- [ ] Hilfe-Tests grün (`TestHelpChaptersMatch`, Skizzen-Test).

### Aufgabe B7: Prüfung, Merge, Testverbund (D1b)

**Abhängigkeiten:** B1–B6.

- [ ] Wie A8, dazu B4 am Testverbund (nur lesend), Browserprüfung: Revision 2 freigeben (zwei Personen),
  danach Wartung abschließen → Protokoll mit ISO-Kopf; Vorschau; Rückfallschalter an/aus; alte Protokolle
  unverändert; 390–1366 px, beide Rahmen, Fiori/Fluent, hell/dunkel; Testdaten entfernen, Prüfkonto sperren.

---

## Zwischenprüfung je Aufgabe

Nach jeder Aufgabe, vor dem Commit: `gofmt -l` leer, `go vet ./...`, die Tests der Aufgabe (mit
`-tags integration` gegen die Labor-DB), bei Web-Aufgaben zusätzlich `go test ./internal/web -run
"TestEveryPage|TestDetailPrint|TestNoRetired|TestDocumentRights|TestColor|TestUI"`. Ein unabhängiger Prüfer
(Claude, günstiges Modell) liest den Diff der Aufgabe gegen diesen Plan; Befunde beheben, dann Commit
„D1a/A3: …“ auf Deutsch.

## Reihenfolge und Abhängigkeiten D1–D9

- **D1a → D1b** (dieser Plan) → **D2** Designer-Editor (braucht Modell, Prüfung, Zeichner) → **D3**
  Firmenvorlagen und Vererbung (braucht Revisionen und Rechte; Overlay, Kopieren, Ebenen) → **D4**
  Auslöser-Modul (verallgemeinert die Protokoll-Regeln; braucht D3 für „geltende Vorlage“).
- **D5** Etiketten und **D6** Folien bauen auf D2–D4 auf und können nacheinander oder parallel laufen
  (eigene Ausgabeschichten); erst dort werden `labels.design` bzw. `terminal.slides.edit` abgebildet.
- **D7** Schichtplan/Briefkopf/Mail nach D2; **D8** weitere Arten nach D4, danach Rückfallwege entfernen;
  **D9** Ausfüllformulare zuletzt (eigener Zusatzentwurf).
- Nutzbar für den Betrieb nach D1–D4: Protokolle mit Vorlagen, Versionen, Firmenvorgabe und Automatik.

## Risiken

- **Rechteabbildung** (A2): Abteilungsebene und Einzelverbote sind fehleranfällig; Gegenmittel:
  vollständige Matrixprüfung je Person × Abteilung × Recht, Vergleich am Testverbund per SQL vor der
  Browserprüfung.
- **Gleichheit** (B1/B3, jetzt als Struktur-/Längenvergleich): jede Änderung an vorhandenen Zeichenwegen kann sie brechen; Gegenmittel:
  Referenz-PDFs vor der ersten Änderung einchecken, neue Typen nur als neue Zweige.
- **Fingerabdruck-Stabilität:** `jsonb` ordnet Schlüssel um, Gleitkommazahlen können anders ausgegeben
  werden; Gegenmittel: Fingerabdruck immer über den typisierten Go-Wert, nie über den Datenbanktext;
  Test mit vertauschten Schlüsseln.
- **Firmendokument ohne Abteilung:** falsch gelöst, könnten Abteilungsrechte Firmenvorlagen ändern;
  Gegenmittel: Platzhalter „keine Abteilung“ und Test `TestCompanyDocNeedsEverywhere`.
- **Senden intern/extern:** heutige Regeln mit externen Empfängern verlieren still ihr Recht, wenn die
  Regel-Person nur `forms.create` hat; Gegenmittel: Abbildung `protocols.send` → beides, Regel ruht mit
  Grund statt still nichts zu tun.
- **Gleichzeitige Pakete:** 0.82.219/0.82.220 und Fuhrpark Teil 3 (Migration 358) laufen parallel;
  Gegenmittel: Prüfung vor dem Merge, Nummern erst dann festschreiben.
- **Bilder am Bestand** (B4): Fotos können seit der Freigabe verschoben sein; das Werkzeug trennt „Bild fehlt“
  von echten Abweichungen.
- **Umfang:** D1a hat 8, D1b 7 Aufgaben; geschätzt D1a rund 2500, D1b rund 1500 Zeilen samt Tests. Wird eine
  Aufgabe deutlich größer, vor dem Weiterbauen teilen statt Tests zu kürzen.
