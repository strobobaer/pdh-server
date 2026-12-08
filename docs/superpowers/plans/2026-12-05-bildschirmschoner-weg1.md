# Bauplan: Bildschirmschoner Weg 1 im PDH (Paket 1, vorläufig 0.82.113)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or
> superpowers:executing-plans to implement this plan task-by-task.
>
> **Bauweise (vom Anwender entschieden, 05.12.2026):** mit Subagenten nach superpowers:subagent-driven-development.

**Voraussetzung: 0.82.112 auf main** („Anmeldung absichern“: `auth_nets.go`, `auth_check.go`, `auth_card.go`,
`auth_throttle.go`, Migration `255_auth_origin`). Vorher nicht beginnen. Versions- und Migrationsnummern sind
**vorläufig** (0.82.113, Migration 256); beim Bau gegen `origin/main` neu vergeben.

**Goal:** Nach der Wartezeit ohne Bedienung meldet das PDH die Person ab (bei nicht gespeicherter Arbeit: Sperre) und
zeigt über dem Fenster die freigegebenen Folien des Infobildschirms für das Schoner-Profil des Geräts – nur lesend, nur
die Abteilung des Profils samt Unterabteilungen.

**Architecture:** `pdh-saver.js` (beide Rahmen) zählt den Leerlauf über alle Fenster eines Browsers
(`BroadcastChannel("pdh-saver")`), ruft `POST /schoner/start` und legt eine Ebene mit `<iframe src="/schoner">` über die
Seite. Der Server zieht das Token zurück und stellt einen **Schoner-Ausweis** (signiertes Token mit `scope: "schoner"`,
Cookie `pdh_saver`, nur `/schoner`) aus. Die Wege unter `/schoner` laufen außerhalb von `authMiddleware` mit eigener
Prüfung. Folien rechnet `buildSlidesDoc` mit einem `slideViewer` (Terminal wie heute, Schoner = Systembenutzer des
Profils, geschnitten mit `DeptLimit`). Der Player zieht aus `terminal.js` nach `web/static/ui/pdh-slides.js`.

**Tech Stack:** Go 1.x, chi, html/template + htmx, PostgreSQL (pgx), JWT HS256, Vanilla-JS (Node für Skripttests).

**Spec:** `docs/superpowers/specs/2026-12-05-bildschirmschoner-design.md`

## Global Constraints

- „springt der Schoner an, ist die Person **abgemeldet**, bei nicht gespeicherter Arbeit wird **gesperrt**; gezeigt wird nur, was für den Schoner **freigegeben** ist, nur lesend.“
- „die Abteilung kommt aus der Einstellung des Schoners (Profil), nicht aus der zuletzt angemeldeten Person.“
- „Ja, Unterabteilungen werden mit angezeigt.“
- „Der Schoner zeigt nicht freigegebene Inhalte oder Daten außerhalb der Abteilung seines Profils.“ (darf nicht passieren)
- „Er zeigt persönliche Daten der zuletzt angemeldeten Person (eigene Aufgaben, Zeiten, Nachrichten).“ (darf nicht passieren)
- „Nach dem Anspringen kann jemand am PC im Namen der Person weiterarbeiten.“ (darf nicht passieren)
- „Gesperrte, nicht gespeicherte Eingaben gehen an eine **andere** Person über; oder die aufweckende Eingabe löst etwas aus (Enter schickt ab, Tippen trifft einen Knopf).“ (darf nicht passieren)
- „Der Schoner verlängert eine Anmeldung oder hält sie am Leben.“ (darf nicht passieren)
- „Ein Gerät außerhalb des Firmennetzes bekommt Abteilungsdaten oder eine Sitzung ohne Ablauf (Regel aus 0.82.112).“ (darf nicht passieren)
- „Paket 1 wird erst gebaut, wenn 0.82.112 auf `main` ist, und nutzt genau diese Funktionen (Herkunft innen/außen, zentrale Prüfung, Bremse) – keine eigene Prüfung von Kennwort, Karte oder Herkunft.“
- „Er bekommt nur Ansichtsrechte (`faults.view`, `tickets.view`, `setup.view`, `downtime.view`, `shifts.view`, `maintenance.view`, `tasks.view`, `projects.view`, `statistics.view`) **in der Abteilung des Profils**“
- „Die Firma kann ihm Rechte nehmen, nie mehr als reine Ansichtsrechte geben.“
- „Ändert sich die Abteilung des Profils, werden die Rechte in derselben Transaktion umgehängt; wird das Profil gelöscht, wird der Benutzer deaktiviert.“
- „Zuordnen nur aus dem Firmennetz (Herkunft „innen“ nach 0.82.112). Kommt ein zugeordnetes Gerät von außen, zeigt es nur Folien ohne Daten. Das Cookie gibt keine Rechte und ist keine Anmeldung; es wählt nur das Profil.“
- „Nur die Bedienung im PDH zählt (kein `IdleDetector`).“
- „Nicht angesprungen wird, solange ein Video oder Vollbild läuft, ein Ziehen läuft oder das Druckfenster offen ist. Fokus in einem eingebetteten Dienst zählt als Bedienung“
- „Der Schoner-Ausweis ist ein signiertes Token mit eigenem Typmerkmal (z. B. `typ: "schoner"`), signiert mit demselben Geheimnis wie die Sitzungstoken, aber **nie als Sitzung angenommen** (Test: Ausweis an `authMiddleware`, `/api/v1` und `middleware.Auth` → 401).“
- „antwortet ein Fenster nicht binnen 2 s, gilt es als „nicht gespeichert“ (im Zweifel sperren). Die Sperre ist an das Token zum Zeitpunkt der Sperre gebunden (Fingerabdruck im Ausweis).“
- „Im Zweifel „ja“: eine Sperre schadet weniger als verlorene Eingaben. Ein Wächter-Test verlangt, dass jedes Skript mit eigenem „nicht gespeichert“-Merker sich in `pdhDirtyChecks` einträgt.“
- „Erfolg ist eine **neue Anmeldung** (neues Token, volle Laufzeit ab jetzt – nichts wird verlängert)“
- „Eingaben liegen nur im Fenster, nie auf dem Server oder im Browserspeicher.“
- „`DeptLimit` ersetzt beim Schoner die Terminal-Abteilungen (`terminalDepartments`) und wird zusätzlich mit den Rechten des Schoner-Benutzers auf Abteilungsebene geschnitten – gezeigt wird nur, was beide Bedingungen erfüllt; im Zweifel weniger. **Freigabe nach dem Update: aus.**“
- „Leere Folien werden ausgelassen; bleibt keine, zeigt der Schoner Uhr und Logo (abgemeldet bzw. gesperrt wird trotzdem). Nach Ablauf des Ausweises: nur Uhr und Logo.“
- „`GET /schoner`, `GET /schoner/slides.json`, `GET /schoner/slides/{id}/image` (nur mit Ausweis, nur freigegebene Folien, setzen nie ein Cookie)“
- „das Terminal verhält sich gleich (Skripttest mit Node)“
- „Nur solange die Folienschau sichtbar ist: `navigator.wakeLock` (nur https). Nicht auf Akku ohne Ladung“
- „Ein/Aus (Vorgabe **aus**), Wartezeit (1–120 min, Vorgabe 10), Sperre hält höchstens (60 min), Ausweis gilt höchstens (12 h), Bildschirm wach halten (an)“
- „„Klassischer Rahmen unverändert“ heißt gleiches Aussehen; das Einbinden von `pdh-saver.js` ist erlaubt, die Goldens werden nur um diese Skriptzeile angepasst.“
- „Die Schoner-Benutzer haben nur Rechte mit Abteilung (`role_permissions`/`user_permissions` mit `department_id`), nie ein Recht überall.“
- Projektregeln (AGENTS.md): Farben, Abstände, Ecken nur aus `tokens.css`; keine Vorlagen-Syntax in `web/static/ui/`; Texte über `pdhT` und `web/i18n/{en,ro,tr,mk}.json`; Fehlertexte über `database.UserError`/`response.Fail`; Handbuch und `CHANGELOG.md` im selben Schritt; Commits deutsch, ohne Attribution.

## Review Focus

1. **Konto ohne Kennwort beim Entsperren:** `checkCurrentPassword` liefert bei `PasswordHash == ""` „OK“ – ein
   Kartenkonto ohne Kennwort ließe sich mit leerem Feld entsperren. Test `TestSaverUnlockNoPasswordAccount` (Aufgabe 8).
2. **Leere Abteilungen gelten als „für alle“:** `HasPermissionInDepartment(…, nil)` ist wahr, sobald das Recht
   irgendwo gilt. Anlage ohne Abteilung, Profil ohne Abteilung, gelöschte oder deaktivierte Profil-Abteilung,
   Grafana-Folie: Test `TestSaverViewerEmptyDepartments` (Aufgabe 3).
3. **Zweites Fenster ruft `start` nach dem ersten:** Das Token ist schon zurückgezogen; der Server antwortet 401 und
   lässt einen vorhandenen Sperr-Ausweis unberührt (sonst wäre die Sperre weg). Test `TestSaverStartTwiceKeepsLock`
   (Aufgabe 7).
4. **Aufweckende Eingabe:** Enter bzw. ein Klick in den ersten 400 ms nach dem Aufwecken darf weder den Sperrdialog
   abschicken noch einen Knopf treffen. Test `TestSaverWakeSwallow` (Aufgabe 11).
5. **Schoner-Benutzer über die Benutzerverwaltung erweitert:** Rolle ändern, Kennwort setzen, Kopplungscode erzeugen
   oder ein Recht überall vergeben → 409. Test `TestSaverUserGuard` (Aufgabe 2).

## Dateistruktur

| Datei | Neu/geändert | Verantwortung |
|---|---|---|
| `migrations/261_screensaver.up.sql` | neu | Rechte, Rolle `bildschirmschoner`, Tabellen, Spalte, Vorgabe-Profil |
| `internal/web/screensaver_profiles.go` | neu | Profile anlegen/ändern/löschen, Schoner-Benutzer und seine Rechte, Schutz gegen Erweitern |
| `internal/web/slide_viewer.go` | neu | `slideViewer`, Abteilungsgrenze, Betrachter für Terminal und Schoner |
| `internal/web/terminal_global.go`, `terminal_plan.go`, `terminal_tasks.go`, `terminal_projects_year.go` | geändert | Folien mit `slideViewer` statt `uid, role` |
| `internal/web/terminal_slides.go`, `terminal_slides_store.go` | geändert | Freigabe-Haken je Folie, Hinweis, Rücknahme beim Speichern |
| `internal/web/screensaver_settings.go` | neu | Firmeneinstellung, Gestaltungskarte, `saverBoot` in `BaseData` |
| `internal/web/screensaver_pass.go` | neu | Schoner-Ausweis (Token, Cookie) |
| `internal/web/screensaver.go` | neu | Wege `/schoner`, `/schoner/start`, `slides.json`, Bilder, Zwischenspeicher |
| `internal/web/screensaver_unlock.go` | neu | `POST /schoner/entsperren` |
| `internal/web/screensaver_device.go` | neu | Gerät zuordnen, Geräte-Cookie |
| `internal/web/handler.go`, `mirror.go`, `perm_gate.go`, `nav.go`, `ribbon.go`, `page_templates.go`, `help.go` | geändert | Routen, Ausnahmen, Gate-Regeln, Menü, Vorlage, Kapitel |
| `web/static/ui/pdh-slides.js`, `web/static/ui/pdh-slides.css` | neu | Player für Terminal und Schoner |
| `web/static/terminal.js`, `web/templates/terminal.gohtml` | geändert | nutzt `pdhSlides.mount`, Folien-CSS ausgelagert |
| `web/templates/screensaver.gohtml`, `web/static/ui/pdh-schoner.js` | neu | Schoner-Seite (eigener Kopf), Aufwecken, Sperrdialog, Wach halten |
| `web/static/ui/pdh-saver.js` | neu | Leerlauf, Fensterabsprache, Ebene, `pdhSaverDirty` |
| `web/static/ui/pdh-app.js`, `pdh-edit.js`, `pdh-stocktake.js`, `pdh-book.js`, `pdh-upload.js`, `web/templates/ms_doc.gohtml` | geändert | Auto-Logout überspringen, Einträge in `pdhDirtyChecks` |
| `web/templates/widgets/frame_shared.gohtml` | geändert | `saver` in `pdh-boot`, Skriptzeile `pdh-saver.js` |
| `web/templates/widgets/screensaver_card.gohtml`, `web/templates/saver_device.gohtml` | neu | Gestaltungskarte, Seite „Bildschirmschoner dieses Geräts“ |
| `web/templates/help.gohtml`, `widgets/help_figures.gohtml`, `web/i18n/*.json` | geändert | Handbuch, Skizze, Übersetzungen |

---

### Aufgabe 1: Migration – Rechte, Tabellen, Vorgabe-Profil

**Files:**
- Create: `migrations/261_screensaver.up.sql`
- Modify: `migrations/checksums.txt`
- Test: `internal/web/screensaver_migration_integration_test.go`

**Interfaces:**
- Consumes: `pdh_uuid_v7()`, Tabellen `permissions`, `role_permissions(role_id, permission_id, department_id)`, `roles(key, label, is_builtin, level)`, `users`, `departments`, `terminal_slides`.
- Produces: Rechte `screensaver.release`, `screensaver.assign` (Kategorie „Leitstand & Dashboards“); Rolle `bildschirmschoner` (level 0, ohne Rechte); Tabellen `screensaver_profiles(id, name, department_id, system_user_id, is_default, created_by, created_at, updated_at)` und `screensaver_devices(id, profile_id, name, secret_hash, created_by, created_at, last_seen_at)`; Spalte `terminal_slides.screensaver_release boolean NOT NULL DEFAULT false`; ein Profil „Allgemein“ mit `is_default = true`.

- [ ] **Schritt 1: Fehlschlagender Test**

```go
//go:build integration

package web

import "testing"

func TestScreensaverMigration(t *testing.T) {
	e := newATEnv(t)
	if n := mustInt(e, `SELECT count(*) FROM permissions WHERE key IN ('screensaver.release','screensaver.assign') AND category = 'Leitstand & Dashboards'`); n != 2 {
		t.Fatalf("Rechte: %d, want 2", n)
	}
	// Jede Rolle mit terminal.slides.edit hat screensaver.release mit derselben Abteilungsebene
	if n := mustInt(e, `SELECT count(*) FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id AND o.key = 'terminal.slides.edit'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions p ON p.id = x.permission_id AND p.key = 'screensaver.release'
		WHERE x.role_id = rp.role_id AND (x.department_id IS NULL OR x.department_id = rp.department_id))`); n != 0 {
		t.Fatalf("%d Rollen mit terminal.slides.edit ohne screensaver.release", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.ui_defaults'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions p ON p.id = x.permission_id AND p.key = 'screensaver.assign'
		WHERE x.role_id = rp.role_id AND (x.department_id IS NULL OR x.department_id = rp.department_id))`); n != 0 {
		t.Fatalf("%d Rollen mit system.ui_defaults ohne screensaver.assign", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_profiles WHERE is_default`); n != 1 {
		t.Fatalf("Vorgaben: %d, want 1", n)
	}
	// Vorgabe: „Allgemein“, ohne Abteilung, eigener Systembenutzer ohne Rechte, nicht anmeldbar
	if n := mustInt(e, `SELECT count(*) FROM screensaver_profiles p JOIN users u ON u.id = p.system_user_id
		WHERE p.is_default AND p.name = 'Allgemein' AND p.department_id IS NULL AND u.is_system_user
		  AND u.role = 'bildschirmschoner' AND u.password_hash = '!' AND u.active
		  AND NOT EXISTS (SELECT 1 FROM user_permissions up WHERE up.user_id = u.id)
		  AND NOT EXISTS (SELECT 1 FROM role_permissions rp JOIN roles r ON r.id = rp.role_id WHERE r.key = 'bildschirmschoner')`); n != 1 {
		t.Fatalf("Vorgabe-Profil falsch angelegt: %d", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_slides WHERE screensaver_release`); n != 0 {
		t.Fatalf("%d Folien nach dem Update freigegeben, want 0", n)
	}
	// Zweite Vorgabe scheitert am Index
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO screensaver_profiles (name, is_default) VALUES ('Zweite Vorgabe', true)`); err == nil {
		t.Fatal("zweite Vorgabe angenommen")
	}
}
```

- [ ] **Schritt 2: Test läuft rot**

```powershell
& 'C:\Program Files\Git\bin\bash.exe' -lc "cd /d/pdh-schoner && export PDH_TEST_DSN='postgres://pdh:lab-pdh-test@127.0.0.1:54330/pdh_test?sslmode=disable' && go test -tags integration ./internal/web -run 'TestScreensaverMigration' -count=1"
```
Erwartet: FAIL (`relation "screensaver_profiles" does not exist`).

- [ ] **Schritt 3: Migration schreiben**

```sql
-- 261_screensaver.up.sql (vorläufige Nummer)
-- Bildschirmschoner Weg 1 (0.82.113): Rechte, Schoner-Profile mit eigenem Systembenutzer,
-- zugeordnete Browser, Freigabe je Folie (nach dem Update für alle Folien aus).

INSERT INTO permissions (key, label, category) VALUES
    ('screensaver.release', 'Folien für den Bildschirmschoner freigeben', 'Leitstand & Dashboards'),
    ('screensaver.assign',  'Browser einem Bildschirmschoner-Profil zuordnen', 'Leitstand & Dashboards')
ON CONFLICT (key) DO NOTHING;

-- Weitergabe mit Abteilungsebene, „überall“ gewinnt (Muster Migration 254)
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'terminal.slides.edit'
  CROSS JOIN permissions p WHERE p.key = 'screensaver.release'
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL WHERE EXCLUDED.department_id IS NULL;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.ui_defaults'
  CROSS JOIN permissions p WHERE p.key = 'screensaver.assign'
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL WHERE EXCLUDED.department_id IS NULL;

-- Rolle der Schoner-Benutzer: ohne Rechte; Rechte nur als Einzelrechte mit Abteilung
INSERT INTO roles (key, label, is_builtin, level) VALUES ('bildschirmschoner', 'Bildschirmschoner', true, 0)
ON CONFLICT (key) DO NOTHING;

CREATE TABLE IF NOT EXISTS screensaver_profiles (
    id             UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name           VARCHAR(100) NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    department_id  UUID REFERENCES departments(id) ON DELETE SET NULL,
    system_user_id UUID UNIQUE REFERENCES users(id) ON DELETE RESTRICT,
    is_default     BOOLEAN NOT NULL DEFAULT false,
    created_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_screensaver_profiles_name ON screensaver_profiles (lower(name));
CREATE UNIQUE INDEX IF NOT EXISTS idx_screensaver_profiles_default ON screensaver_profiles (is_default) WHERE is_default;

CREATE TABLE IF NOT EXISTS screensaver_devices (
    id           UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    profile_id   UUID NOT NULL REFERENCES screensaver_profiles(id) ON DELETE RESTRICT,
    name         VARCHAR(100) NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    secret_hash  TEXT NOT NULL UNIQUE,
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_screensaver_devices_profile ON screensaver_devices (profile_id);

ALTER TABLE terminal_slides ADD COLUMN IF NOT EXISTS screensaver_release BOOLEAN NOT NULL DEFAULT false;

-- Vorgabe-Profil „Allgemein“ samt Systembenutzer (kein Kennwort: '!' passt zu keinem bcrypt-Hash)
DO $$
DECLARE uid UUID;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM screensaver_profiles WHERE is_default) THEN
        INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone, is_system_user, active)
        VALUES ('schoner-' || substr(md5(random()::text), 1, 12), 'schoner-allgemein@schoner.invalid', '!',
                'Bildschirmschoner', 'Allgemein', 'bildschirmschoner', '', '', true, true)
        RETURNING id INTO uid;
        INSERT INTO screensaver_profiles (name, system_user_id, is_default) VALUES ('Allgemein', uid, true);
    END IF;
END $$;
```

Danach in Git Bash: `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen -count=1` (trägt die
Prüfsumme in `migrations/checksums.txt` ein).

- [ ] **Schritt 4: Test grün** – Befehl aus Schritt 2, zusätzlich `-run 'TestScreensaverMigration|TestMigrationsFrozen|TestUUIDv7Policy'` mit `./internal/web ./pkg/database`. Erwartet: PASS.

- [ ] **Schritt 5: Commit** – `git add migrations/261_screensaver.up.sql migrations/checksums.txt internal/web/screensaver_migration_integration_test.go` und `git commit -m "Bildschirmschoner: Migration mit Rechten, Profilen und Freigabe je Folie (0.82.113)"`

---

### Aufgabe 2: Schoner-Profile und Schutz des Schoner-Benutzers

**Files:**
- Create: `internal/web/screensaver_profiles.go`
- Modify: `internal/web/handler.go` (Middleware `saverUserGuard` in `Routes()` nach `authMiddleware`), `internal/web/user_permissions.go` (`UserPermissionSetWeb`)
- Test: `internal/web/screensaver_profiles_integration_test.go`

**Interfaces:**
- Consumes: `rbac.Service.RefreshCache(ctx)`, `h.addHistory(ctx, refType, id, action, field, old, new, msg, by)`, `database.UserError`.
- Produces:
```go
type saverProfile struct {
	ID, Name, DepartmentID, DepartmentName, SystemUserID string
	IsDefault                                            bool
	Devices                                              int
}
var saverViewPerms = []string{"faults.view", "tickets.view", "setup.view", "downtime.view", "shifts.view",
	"maintenance.view", "tasks.view", "projects.view", "statistics.view"}
var errSaverDefault = errors.New("Das Vorgabe-Profil kann nicht gelöscht werden.")
var errSaverDefaultDept = errors.New("Das Vorgabe-Profil hat keine Abteilung.")
var errSaverUser = errors.New("Dieser Benutzer gehört zu einem Bildschirmschoner-Profil und wird dort verwaltet.")
func (h *Handler) listSaverProfiles(ctx context.Context) ([]saverProfile, error)
func (h *Handler) saverProfileByID(ctx context.Context, id string) (saverProfile, error)
func (h *Handler) defaultSaverProfile(ctx context.Context) (saverProfile, error)
func (h *Handler) createSaverProfile(ctx context.Context, name, deptID, by string) (saverProfile, error)
func (h *Handler) updateSaverProfile(ctx context.Context, id, name, deptID, by string) error
func (h *Handler) deleteSaverProfile(ctx context.Context, id, by string) error
func (h *Handler) isSaverUser(ctx context.Context, uid string) bool
func (h *Handler) saverUserGuard(next http.Handler) http.Handler
```

- [ ] **Schritt 1: Fehlschlagende Tests**

```go
//go:build integration

package web

// saverH: Handler mit Datenbank, Rechten, Benutzerdienst und Vorlagen für die Schoner-Tests.
func (e *atEnv) saverH() *Handler {
	return &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim",
		users: users.NewService(users.NewRepository(e.pool), "test-geheim", 1), tmpl: loadTestTemplates(e.t)}
}

func TestSaverProfileLifecycle(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("spadm", "admin", false)
	d1, d2 := e.dept("SchonerA"), e.dept("SchonerB")
	p, err := h.createSaverProfile(e.ctx, "Halle 2 "+e.sfx, d1, admin)
	e.must(err)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	// Systembenutzer: System, nicht anmeldbar, genau die neun Ansichtsrechte in d1
	if n := mustInt(e, `SELECT count(*) FROM users WHERE id = $1::uuid AND is_system_user AND role = 'bildschirmschoner' AND password_hash = '!'`, p.SystemUserID); n != 1 {
		t.Fatal("Schoner-Benutzer fehlt oder anmeldbar")
	}
	if n := mustInt(e, `SELECT count(*) FROM user_permissions up JOIN permissions pe ON pe.id = up.permission_id
		WHERE up.user_id = $1::uuid AND up.granted AND up.department_id = $2::uuid AND pe.key = ANY($3)`, p.SystemUserID, d1, saverViewPerms); n != 9 {
		t.Fatalf("Ansichtsrechte in d1: %d, want 9", n)
	}
	// Ein Verbot bleibt beim Umhängen, die Erlaubnisse wandern nach d2
	e.exec(`UPDATE user_permissions SET granted = false, department_id = NULL WHERE user_id = $1::uuid
		AND permission_id = (SELECT id FROM permissions WHERE key = 'statistics.view')`, p.SystemUserID)
	e.must(h.updateSaverProfile(e.ctx, p.ID, p.Name, d2, admin))
	if n := mustInt(e, `SELECT count(*) FROM user_permissions WHERE user_id = $1::uuid AND granted AND department_id = $2::uuid`, p.SystemUserID, d2); n != 8 {
		t.Fatalf("Erlaubnisse in d2: %d, want 8", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM user_permissions WHERE user_id = $1::uuid AND granted AND (department_id IS NULL OR department_id <> $2::uuid)`, p.SystemUserID, d2); n != 0 {
		t.Fatalf("%d Erlaubnisse außerhalb von d2", n)
	}
	// Ohne Abteilung: keine Erlaubnisse
	e.must(h.updateSaverProfile(e.ctx, p.ID, p.Name, "", admin))
	if n := mustInt(e, `SELECT count(*) FROM user_permissions WHERE user_id = $1::uuid AND granted`, p.SystemUserID); n != 0 {
		t.Fatalf("Profil ohne Abteilung hat %d Erlaubnisse", n)
	}
	// Löschen: Geräte auf die Vorgabe, Benutzer deaktiviert
	def, err := h.defaultSaverProfile(e.ctx)
	e.must(err)
	dev := e.id(`INSERT INTO screensaver_devices (profile_id, name, secret_hash) VALUES ($1::uuid, 'PC', md5(random()::text)) RETURNING id::text`, p.ID)
	t.Cleanup(func() { e.exec(`DELETE FROM screensaver_devices WHERE id = $1::uuid`, dev) })
	e.must(h.deleteSaverProfile(e.ctx, p.ID, admin))
	if got := e.id(`SELECT profile_id::text FROM screensaver_devices WHERE id = $1::uuid`, dev); got != def.ID {
		t.Fatalf("Gerät hängt an %s, want Vorgabe %s", got, def.ID)
	}
	if n := mustInt(e, `SELECT count(*) FROM users WHERE id = $1::uuid AND NOT active`, p.SystemUserID); n != 1 {
		t.Fatal("Schoner-Benutzer nach dem Löschen noch aktiv")
	}
	if err := h.deleteSaverProfile(e.ctx, def.ID, admin); !errors.Is(err, errSaverDefault) {
		t.Fatalf("Vorgabe löschen: %v, want errSaverDefault", err)
	}
	// Vorgabe: nie eine Abteilung (vom Anwender entschieden), Umbenennen erlaubt
	if err := h.updateSaverProfile(e.ctx, def.ID, def.Name, d1, admin); !errors.Is(err, errSaverDefaultDept) {
		t.Fatalf("Vorgabe mit Abteilung: %v, want errSaverDefaultDept", err)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_profiles WHERE id = $1::uuid AND department_id IS NULL`, def.ID); n != 1 {
		t.Fatal("Vorgabe hat eine Abteilung bekommen")
	}
	if n := mustInt(e, `SELECT count(*) FROM user_permissions WHERE user_id = $1::uuid`, def.SystemUserID); n != 0 {
		t.Fatalf("Schoner-Benutzer der Vorgabe hat %d Rechte", n)
	}
	e.must(h.updateSaverProfile(e.ctx, def.ID, "Allgemein "+e.sfx, "", admin))
	e.must(h.updateSaverProfile(e.ctx, def.ID, def.Name, "", admin))
}

func TestSaverUserGuard(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("sgadm", "admin", false)
	d := e.dept("SchonerG")
	p, err := h.createSaverProfile(e.ctx, "Guard "+e.sfx, d, admin)
	e.must(err)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	au, _ := h.users.GetByID(e.ctx, admin)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, path := range []string{
		"/users/" + p.SystemUserID + "/role-web", "/users/" + p.SystemUserID + "/terminal-code",
		"/api/v1/users/" + p.SystemUserID + "/password", "/users/" + p.SystemUserID + "/delete",
	} {
		rec := httptest.NewRecorder()
		h.saverUserGuard(next).ServeHTTP(rec, withUser(httptest.NewRequest("POST", path, nil), au))
		if rec.Code != http.StatusConflict {
			t.Errorf("POST %s: %d, want 409", path, rec.Code)
		}
	}
	// /users/save-web mit der Kennung des Schoner-Benutzers
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/users/save-web", strings.NewReader("id="+p.SystemUserID+"&role=admin"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.saverUserGuard(next).ServeHTTP(rec, withUser(req, au))
	if rec.Code != http.StatusConflict {
		t.Errorf("save-web: %d, want 409", rec.Code)
	}
	// Rechte: Ansichtsrecht in der Profil-Abteilung ja, überall nein, Schreibrecht nein
	set := func(perm, dept string) int {
		form := url.Values{"permission_id": {e.id(`SELECT id::text FROM permissions WHERE key = $1`, perm)}, "mode": {"allow"}, "department_id": {dept}}
		r := httptest.NewRequest("POST", "/users/"+p.SystemUserID+"/permissions", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", p.SystemUserID)
		r = withUser(r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)), au)
		w := httptest.NewRecorder()
		h.UserPermissionSetWeb(w, r)
		return w.Code
	}
	if c := set("faults.view", d); c != http.StatusOK {
		t.Errorf("faults.view in Profil-Abteilung: %d, want 200", c)
	}
	if c := set("faults.view", ""); c != http.StatusConflict {
		t.Errorf("faults.view überall: %d, want 409", c)
	}
	if c := set("faults.edit", d); c != http.StatusConflict {
		t.Errorf("faults.edit: %d, want 409", c)
	}
	// Andere Benutzer bleiben unberührt
	other := e.user("sgother", "viewer", false)
	rec = httptest.NewRecorder()
	h.saverUserGuard(next).ServeHTTP(rec, withUser(httptest.NewRequest("POST", "/users/"+other+"/role-web", nil), au))
	if rec.Code != http.StatusOK {
		t.Errorf("anderer Benutzer: %d, want 200", rec.Code)
	}
}
```

- [ ] **Schritt 2: Rot** – Befehl wie Aufgabe 1 mit `-run 'TestSaverProfileLifecycle|TestSaverUserGuard'`. Erwartet: Build-Fehler (`undefined: createSaverProfile`).

- [ ] **Schritt 3: Umsetzung**
  - `createSaverProfile`: in einer Transaktion Benutzer anlegen (`username` = `"schoner-" + kurze Zufallskennung`,
    E-Mail `<username>@schoner.invalid`, `password_hash '!'`, Vorname „Bildschirmschoner“, Nachname = Profilname,
    Rolle `bildschirmschoner`, `is_system_user`, `active`), Profil einfügen, bei Abteilung die neun Rechte aus
    `saverViewPerms` als `user_permissions(granted=true, department_id=$dept)` eintragen. Name leer oder über 100
    Zeichen → `database.UserError`-taugliche Meldung „Name 1–100 Zeichen“; doppelter Name → „Name schon vergeben“.
  - `updateSaverProfile`: Vorgabe-Profil mit `deptID != ""` → `errSaverDefaultDept` (nichts geändert); sonst in einer Transaktion Name/Abteilung setzen, Nachname des Benutzers nachziehen; bei
    geänderter Abteilung `DELETE FROM user_permissions WHERE user_id=$1 AND granted`, danach die Rechte aus
    `saverViewPerms`, für die kein Verbot (`granted=false`) besteht, neu in der Abteilung eintragen.
  - `deleteSaverProfile`: Vorgabe → `errSaverDefault`; sonst Geräte `UPDATE … SET profile_id = <Vorgabe>`,
    Profil löschen, `UPDATE users SET active=false WHERE id = system_user_id`. Alle drei Wege danach
    `h.rbac.RefreshCache(ctx)` und `h.addHistory(ctx, "screensaver_profile", id, …)`.
  - `isSaverUser`: `SELECT EXISTS (SELECT 1 FROM screensaver_profiles WHERE system_user_id = $1::uuid)` (Fehler → true).
  - `saverUserGuard`: nur Methoden ≠ GET/HEAD; Pfad `^/(?:api/v1/)?users/([0-9a-f-]{36})(?:/|$)` außer Endung
    `/permissions`, sowie `/users/save-web` mit Formularfeld `id` → bei `isSaverUser` `response.Fail` 409 mit
    `errSaverUser`. Body von `save-web` per `r.ParseForm()` lesen (der Handler liest danach dieselben Werte aus `r.Form`).
  - `UserPermissionSetWeb`: nach dem Laden von `target` – ist es ein Schoner-Benutzer, dann bei `mode == "allow"` nur
    Schlüssel aus `saverViewPerms` und nur `dept == Profil-Abteilung` (sonst 409 `errSaverUser`); `deny`/`clear` erlaubt.
- [ ] **Schritt 4: Grün** – derselbe Befehl. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner: Profile mit eigenem Systembenutzer, Schutz in der Benutzerverwaltung"`

---

### Aufgabe 3: Betrachter für die Folien (`slideViewer`)

**Files:**
- Create: `internal/web/slide_viewer.go`
- Modify: `internal/web/terminal_global.go` (`buildSlidesDoc`, `terminalPermittedInfra`, `TerminalSlidesJSON`), `internal/web/terminal_plan.go` (`planSlideScope`, `planSlide`), Dateien mit `tasksSlide` und `projectsYearSlide`, `internal/web/terminal_slides_store.go` (Feld `SaverRelease`, `slideColumns`, `scanSlide`)
- Test: `internal/web/slide_viewer_integration_test.go`

**Interfaces:**
- Consumes: `saverProfile` (Aufgabe 2), `h.terminalInfraLookup`, `rbac.HasPermissionInDepartment`, `h.queryStrings`.
- Produces:
```go
type slideViewer struct {
	UserID    string
	Role      string
	Saver     bool     // Bildschirmschoner: nur freigegebene Folien, Grenze DeptLimit
	DeptLimit []string // Abteilung des Profils samt Unterabteilungen (nur aktive); leer = keine Datenfolien
}
func (h *Handler) terminalViewer(ctx context.Context, uid string) (slideViewer, error)
func (h *Handler) saverViewer(ctx context.Context, p saverProfile, inside bool) (slideViewer, error)
func (v slideViewer) deptOK(depts []string) bool
func (v slideViewer) dataAllowed() bool
func (v slideViewer) imageBase() string // "/terminal/slides/" bzw. "/schoner/slides/"
func (h *Handler) buildSlidesDoc(ctx context.Context, v slideViewer) (terminalSlidesDoc, error)
func (h *Handler) terminalPermittedInfra(gi *globalInfra, v slideViewer, perm string, set map[string]bool) []string
func (h *Handler) planSlideScope(ctx context.Context, v slideViewer, perm string, selected []string) (planScope, error)
func (h *Handler) planSlide(ctx context.Context, v slideViewer, s terminalSlide, now time.Time) (*planSlideData, error)
func (h *Handler) tasksSlide(ctx context.Context, v slideViewer, s terminalSlide, now time.Time) (*tasksSlideData, error)
func (h *Handler) projectsYearSlide(ctx context.Context, v slideViewer, s terminalSlide, now time.Time) (*projectsYearData, error)
// terminalSlide bekommt: SaverRelease bool
```

- [ ] **Schritt 1: Fehlschlagende Tests**

```go
//go:build integration

package web

// saverSlide legt eine aktive Folie an (released = Haken „Für den Bildschirmschoner freigegeben“).
func (e *atEnv) saverSlide(kind string, released bool, infra string) string {
	e.t.Helper()
	id := e.id(`INSERT INTO terminal_slides (kind, title, body, active, duration_seconds, show_faults, show_tickets, screensaver_release, infra_ids)
		VALUES ($1, 'Folie '||$1, '', true, 10, true, true, $2, CASE WHEN $3 = '' THEN '{}'::uuid[] ELSE ARRAY[$3::uuid] END) RETURNING id::text`, kind, released, infra)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_slides WHERE id = $1::uuid`, id) })
	return id
}

func slideByID(doc terminalSlidesDoc, id string) *terminalSlideJSON {
	for i := range doc.Slides {
		if doc.Slides[i].ID == id {
			return &doc.Slides[i]
		}
	}
	return nil
}

func TestSaverViewerDepartmentLimit(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("svadm", "admin", false)
	top, other := e.dept("SVTop"), e.dept("SVOther")
	sub := e.dept("SVSub")
	e.exec(`UPDATE departments SET parent_id = $1::uuid WHERE id = $2::uuid`, top, sub)
	inSub, inOther := e.infra("SVAnlageSub", sub, ""), e.infra("SVAnlageOther", other, "")
	e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('SV-Sub', 'open', $1::uuid, $2::uuid) RETURNING id::text`, inSub, admin)
	e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('SV-Other', 'open', $1::uuid, $2::uuid) RETURNING id::text`, inOther, admin)
	p, err := h.createSaverProfile(e.ctx, "SV "+e.sfx, top, admin)
	e.must(err)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	e.warm()
	freiSub := e.saverSlide(slideKindVorgaenge, true, inSub)
	freiOther := e.saverSlide(slideKindVorgaenge, true, inOther)
	nichtFrei := e.saverSlide(slideKindText, false, "")

	v, err := h.saverViewer(e.ctx, p, true)
	e.must(err)
	doc, err := h.buildSlidesDoc(e.ctx, v)
	e.must(err)
	if s := slideByID(doc, freiSub); s == nil || s.FaultsTotal != 1 || s.Faults[0].Title != "SV-Sub" {
		t.Fatalf("Unterabteilung nicht gezeigt: %+v", s)
	}
	if s := slideByID(doc, freiOther); s != nil {
		t.Fatalf("Folie mit fremder Abteilung gezeigt (leer muss entfallen): %+v", s)
	}
	if slideByID(doc, nichtFrei) != nil {
		t.Fatal("nicht freigegebene Folie gezeigt")
	}
	// Recht genommen: Verbot schneidet, obwohl die Anlage in DeptLimit liegt
	e.exec(`UPDATE user_permissions SET granted = false, department_id = NULL WHERE user_id = $1::uuid
		AND permission_id = (SELECT id FROM permissions WHERE key = 'faults.view')`, p.SystemUserID)
	e.warm()
	doc, err = h.buildSlidesDoc(e.ctx, v)
	e.must(err)
	if s := slideByID(doc, freiSub); s != nil && s.FaultsTotal != 0 {
		t.Fatalf("ohne faults.view noch %d Störungen", s.FaultsTotal)
	}
	// Von außen: nur Folien ohne Daten
	vOut, err := h.saverViewer(e.ctx, p, false)
	e.must(err)
	if vOut.dataAllowed() {
		t.Fatal("außen: Datenfolien erlaubt")
	}
	// Terminal unverändert: nicht freigegebene Folie bleibt dort sichtbar
	tu := e.user("svterm", "terminal", true)
	tv, err := h.terminalViewer(e.ctx, tu)
	e.must(err)
	tdoc, err := h.buildSlidesDoc(e.ctx, tv)
	e.must(err)
	if slideByID(tdoc, nichtFrei) == nil {
		t.Fatal("Terminal sieht die nicht freigegebene Folie nicht mehr")
	}
	if v.imageBase() != "/schoner/slides/" || tv.imageBase() != "/terminal/slides/" {
		t.Fatal("Bildadressen von Schoner und Terminal")
	}
}

func TestSaverViewerEmptyDepartments(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("seadm", "admin", false)
	d := e.dept("SEDept")
	ohneAbt := e.infra("SEOhneAbt", "", "")
	e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('SE-Ohne', 'open', $1::uuid, $2::uuid) RETURNING id::text`, ohneAbt, admin)
	p, err := h.createSaverProfile(e.ctx, "SE "+e.sfx, d, admin)
	e.must(err)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	e.warm()
	fol := e.saverSlide(slideKindVorgaenge, true, ohneAbt)
	graf := e.id(`INSERT INTO terminal_slides (kind, title, body, active, duration_seconds, screensaver_release, url)
		VALUES ($1, 'G', '', true, 10, true, '/grafana/d/x') RETURNING id::text`, slideKindGrafana)
	t.Cleanup(func() { e.exec(`DELETE FROM terminal_slides WHERE id = $1::uuid`, graf) })
	text := e.saverSlide(slideKindText, true, "")

	v, err := h.saverViewer(e.ctx, p, true)
	e.must(err)
	doc, err := h.buildSlidesDoc(e.ctx, v)
	e.must(err)
	if slideByID(doc, fol) != nil {
		t.Fatal("Anlage ohne Abteilung gezeigt")
	}
	if slideByID(doc, graf) == nil {
		t.Fatal("Grafana mit statistics.view in der Abteilung fehlt")
	}
	// Profil ohne Abteilung: nur Text, kein Grafana
	e.must(h.updateSaverProfile(e.ctx, p.ID, p.Name, "", admin))
	p, _ = h.saverProfileByID(e.ctx, p.ID)
	v, _ = h.saverViewer(e.ctx, p, true)
	doc, err = h.buildSlidesDoc(e.ctx, v)
	e.must(err)
	if slideByID(doc, graf) != nil || slideByID(doc, fol) != nil || slideByID(doc, text) == nil {
		t.Fatalf("Profil ohne Abteilung: %d Folien", len(doc.Slides))
	}
	// Abteilung deaktiviert: DeptLimit leer
	e.must(h.updateSaverProfile(e.ctx, p.ID, p.Name, d, admin))
	e.exec(`UPDATE departments SET active = false WHERE id = $1::uuid`, d)
	p, _ = h.saverProfileByID(e.ctx, p.ID)
	v, _ = h.saverViewer(e.ctx, p, true)
	if len(v.DeptLimit) != 0 || v.dataAllowed() {
		t.Fatalf("deaktivierte Abteilung: DeptLimit %v", v.DeptLimit)
	}
}
```

Die Spalten stammen aus `slideColumns` (`infra_ids`, `show_faults`, `show_tickets`, `url`); der Test nutzt nur
Spalten, die `saveTerminalSlide` schreibt.

- [ ] **Schritt 2: Rot** – `-run 'TestSaverViewer'`. Erwartet: Build-Fehler (`undefined: saverViewer`).

- [ ] **Schritt 3: Umsetzung**
  - `terminalViewer`: Rolle über `h.terminalInfraLookup(ctx, uid)`, `Saver=false`.
  - `saverViewer`: `UserID = p.SystemUserID`, `Role = "bildschirmschoner"`, `Saver = true`; `DeptLimit` nur wenn
    `inside && p.DepartmentID != ""`: rekursive Abfrage über `departments.parent_id` (Tiefe ≤ 50) ab der
    Profil-Abteilung, nur `active`. `is_global` erweitert nichts.
  - `deptOK`: Terminal → true; Schoner → mindestens eine Abteilung von `depts` in `DeptLimit` (leere `depts` → false).
  - `dataAllowed`: `!v.Saver || len(v.DeptLimit) > 0`.
  - `buildSlidesDoc(ctx, v)`: `Idle` nur für Terminals (`v.Saver` → 0); Schoner überspringt Folien mit
    `!s.SaverRelease`; ohne `dataAllowed()` alle Datenfolien (Vorgänge, Statistik, Planung, Aufgaben, Projekte,
    Grafana) überspringen; Grafana zusätzlich nur, wenn `len(DeptLimit) > 0` und
    `HasPermissionInDepartment(v.UserID, v.Role, "statistics.view", v.DeptLimit)`; eine Schoner-Datenfolie ohne
    erlaubte Anlage bzw. mit leerem Planungsumfang (`planScope.empty()`) entfällt; `ImageURL` mit `v.imageBase()`;
    `doc.FrameCSP = frameCSP(gezeigte Folien)`; `slideStatsCached(ctx, v.UserID, …)` (Schlüssel = Schoner-Benutzer,
    also je Profil).
  - `terminalPermittedInfra`: zuerst `v.deptOK(gi.depts[id])`, dann wie bisher.
  - `planSlideScope(ctx, v, …)`: beim Schoner `term = v.DeptLimit` statt `terminalDepartments`, und nie `NoDept`.
    `planSlide`, `tasksSlide`, `projectsYearSlide` reichen `v` durch.
  - `TerminalSlidesJSON`: `v, err := h.terminalViewer(ctx, uid)`; alle übrigen Aufrufer von `buildSlidesDoc` ebenso.
  - `terminalSlide.SaverRelease` in `slideColumns`/`scanSlide` lesen (Schreiben folgt in Aufgabe 4).
- [ ] **Schritt 4: Grün** – `-run 'TestSaverViewer|TestTerminalGlobal|TestTerminalPlan|TestTerminalStats|TestTerminalSlides'` (Integration) und ohne Tag `go test ./internal/web -run 'TestTerminal' -count=1`. Erwartet: PASS (die auf `main` bekannten roten Terminal-Tests aus AGENTS.md vorher und nachher gleich).
- [ ] **Schritt 5: Commit** – `git commit -m "Folien: Betrachter für Terminal und Bildschirmschoner mit Abteilungsgrenze"`

---

### Aufgabe 4: Freigabe je Folie auf der Seite „Infobildschirm“

**Files:**
- Modify: `internal/web/terminal_slides.go` (`TerminalSlideSaveWeb`, `TerminalSlidesPage`, neuer Handler), `internal/web/terminal_slides_store.go` (`saveTerminalSlide`), `internal/web/handler.go` (Route), `internal/web/perm_gate.go` (Regel), `web/templates/terminal_slides.gohtml`, `web/templates/help.gohtml` (Kapitel `infobildschirm`), `web/i18n/*.json`
- Test: `internal/web/screensaver_release_integration_test.go`

**Interfaces:**
- Consumes: `permTerminalSlides`, `slidesAllowed`, `notifySlideTerminals`, `h.addHistory`.
- Produces: `const permSaverRelease = "screensaver.release"`; `func (h *Handler) TerminalSlideSaverWeb(w http.ResponseWriter, r *http.Request)` an `POST /terminal-slides/{id}/schoner` (Formular `on=1|0`); `func (h *Handler) saverReleaseCount(ctx context.Context) int`; Ereignis `h.saverSlidesChanged()` (leert den Zwischenspeicher aus Aufgabe 7; bis dahin leerer Rumpf).

- [ ] **Schritt 1: Fehlschlagender Test**

```go
func TestSaverSlideRelease(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	editor := e.user("srEdit", "viewer", false)
	e.grant(editor, "terminal.slides.edit", "", true)
	releaser := e.user("srRel", "viewer", false)
	e.grant(releaser, "terminal.slides.edit", "", true)
	e.grant(releaser, "screensaver.release", "", true)
	e.warm()
	id := e.saverSlide(slideKindText, false, "")
	post := func(uid, path string, form url.Values) int {
		u, _ := h.users.GetByID(e.ctx, uid)
		r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", id)
		r = withUser(r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)), u)
		w := httptest.NewRecorder()
		if strings.HasSuffix(path, "/schoner") {
			h.TerminalSlideSaverWeb(w, r)
		} else {
			h.TerminalSlideSaveWeb(w, r)
		}
		return w.Code
	}
	if c := post(editor, "/terminal-slides/"+id+"/schoner", url.Values{"on": {"1"}}); c != http.StatusForbidden {
		t.Fatalf("ohne Recht: %d, want 403", c)
	}
	if c := post(releaser, "/terminal-slides/"+id+"/schoner", url.Values{"on": {"1"}}); c >= 400 {
		t.Fatalf("mit Recht: %d", c)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_slides WHERE id = $1::uuid AND screensaver_release`, id); n != 1 {
		t.Fatal("nicht freigegeben")
	}
	// Speichern ohne Freigabe-Recht nimmt die Freigabe zurück
	post(editor, "/terminal-slides/"+id, url.Values{"kind": {slideKindText}, "title": {"Geändert"}, "duration": {"10"}, "active": {"1"}})
	if n := mustInt(e, `SELECT count(*) FROM terminal_slides WHERE id = $1::uuid AND screensaver_release`, id); n != 0 {
		t.Fatal("Freigabe blieb nach Änderung ohne Recht")
	}
	// Neue Folie startet unfreigegeben, auch wenn der Anlegende das Recht hat
	post(releaser, "/terminal-slides", url.Values{"kind": {slideKindText}, "title": {"Neu " + e.sfx}, "duration": {"10"}, "active": {"1"}, "screensaver_release": {"1"}})
	if n := mustInt(e, `SELECT count(*) FROM terminal_slides WHERE title = $1 AND screensaver_release`, "Neu "+e.sfx); n != 0 {
		t.Fatal("neue Folie freigegeben angelegt")
	}
	e.exec(`DELETE FROM terminal_slides WHERE title = $1`, "Neu "+e.sfx)
}

func TestSaverReleaseHint(t *testing.T) {
	tmpl := loadTestTemplates(t)
	out := renderPage(t, tmpl, "terminal_slides", map[string]any{"SaverReleased": 0, "SaverOn": true, "CanRelease": true})
	if !strings.Contains(out, `data-saver-hint`) {
		t.Fatal("Hinweis „keine Folie für den Bildschirmschoner freigegeben“ fehlt")
	}
}
```

Die Datenstruktur der Seite (`SaverReleased`, `SaverOn`, `CanRelease`) beim Bau an den vorhandenen Seitentyp von
`TerminalSlidesPage` anhängen; der Test rendert über `renderPage` mit denselben Feldnamen.

- [ ] **Schritt 2: Rot** – `-run 'TestSaverSlideRelease|TestSaverReleaseHint'` (Integration bzw. ohne Tag). Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung**
  - Route `r.Post("/terminal-slides/{id}/schoner", h.TerminalSlideSaverWeb)`; `gateRules`:
    `gr("POST", permSaverRelease, "", false, "^/terminal-slides"+gID+"/schoner$")`. Die bestehende Regex
    `^/terminal-slides(?:…(?:/delete|/move)?)?/?$` trifft `/schoner` nicht – nichts daran ändern.
  - Handler: `slidesAllowed(r)` und `h.hasPerm(r, permSaverRelease)` (Recht überall, wie die Folienseite), setzt
    die Spalte, Verlauf `addHistory(ctx, "terminal_slide", id, "update", "screensaver_release", alt, neu, "", uid)`,
    `notifySlideTerminals`, `saverSlidesChanged()`, Antwort wie die übrigen Folienaktionen (HX-Refresh).
  - `saveTerminalSlide`: INSERT schreibt immer `false`; UPDATE setzt `screensaver_release = false`, wenn sich Inhalt
    geändert hat und der Speichernde `permSaverRelease` nicht hat; mit Recht bleibt der Wert.
  - Vorlage: Schalter „Für den Bildschirmschoner freigegeben“ je Zeile (nur mit `CanRelease`, sonst Schild
    „freigegeben“/leer); über der Liste `<div class="hint" data-saver-hint>` „Keine Folie ist für den
    Bildschirmschoner freigegeben – er zeigt nur Uhr und Logo.“, solange `SaverReleased == 0`.
  - Handbuch, Kapitel `infobildschirm`: Abschnitt „Folien für den Bildschirmschoner freigeben“ als `.hb-howto` mit
    `.hb-steps` (Folie öffnen → Schalter → nur freigegebene Folien erscheinen; nach dem Update ist keine freigegeben;
    wer ohne das Recht eine Folie ändert, nimmt die Freigabe zurück).
  - Texte in `web/i18n/{en,ro,tr,mk}.json`.
- [ ] **Schritt 4: Grün** – derselbe Befehl plus `-run 'TestHelp'`. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Infobildschirm: Folien für den Bildschirmschoner freigeben"`

---

### Aufgabe 5: Firmeneinstellung und Gestaltungskarte

**Files:**
- Create: `internal/web/screensaver_settings.go`, `web/templates/widgets/screensaver_card.gohtml`
- Modify: `internal/web/ui_catalog.go` (Karte einbinden), `internal/web/handler.go` (`BaseData.Saver`, `baseData`, Routen), `internal/web/perm_gate.go`, `web/templates/widgets/frame_shared.gohtml` (`saver` im `pdh-boot`), `web/templates/help.gohtml` (Kapitel `admin`), `web/i18n/*.json`
- Test: `internal/web/screensaver_settings_test.go`, `internal/web/screensaver_settings_integration_test.go`

**Interfaces:**
- Consumes: `h.appSetting`, `h.setAppSetting`, `permUIDefaults`, `listSaverProfiles`, `createSaverProfile`, `updateSaverProfile`, `deleteSaverProfile`.
- Produces:
```go
type saverSettings struct {
	On        bool
	IdleMin   int  // 1–120, Vorgabe 10
	LockMin   int  // 5–480, Vorgabe 60
	PassHours int  // 1–24, Vorgabe 12
	Wake      bool // Vorgabe true
}
type saverBoot struct {
	On   bool `json:"on"`
	Idle int  `json:"idle"` // Sekunden = min(Wartezeit, Auto-Logout)
	Wake bool `json:"wake"`
	Lock int  `json:"lock"` // Sekunden
}
func (h *Handler) currentSaverSettings(ctx context.Context) saverSettings // aus h.saverCache, 60 s
// Handler bekommt das Feld saverCache saverSettingsCache mit set(saverSettings), clear(), get() (saverSettings, bool)
func parseSaverSettings(get func(string) string) saverSettings
func (h *Handler) saverBootFor(r *http.Request, d *BaseData) saverBoot
func (h *Handler) SaverSettingsSave(w http.ResponseWriter, r *http.Request)   // POST /admin/gestaltung/schoner
func (h *Handler) SaverProfileSave(w http.ResponseWriter, r *http.Request)    // POST /admin/gestaltung/schoner/profil
func (h *Handler) SaverProfileDelete(w http.ResponseWriter, r *http.Request)  // POST /admin/gestaltung/schoner/profil/{id}/delete
func (h *Handler) SaverDeviceAdminSave(w http.ResponseWriter, r *http.Request)   // POST /admin/gestaltung/schoner/geraet/{id}
func (h *Handler) SaverDeviceAdminDelete(w http.ResponseWriter, r *http.Request) // POST /admin/gestaltung/schoner/geraet/{id}/delete
// BaseData bekommt: Saver saverBoot
```
Schlüssel in `app_settings`: `screensaver.on`, `screensaver.idle_minutes`, `screensaver.lock_minutes`,
`screensaver.pass_hours`, `screensaver.wake`.

- [ ] **Schritt 1: Fehlschlagende Tests**

```go
func TestParseSaverSettings(t *testing.T) {
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if s := parseSaverSettings(get(nil)); s.On || s.IdleMin != 10 || s.LockMin != 60 || s.PassHours != 12 || !s.Wake {
		t.Fatalf("Vorgaben: %+v", s)
	}
	s := parseSaverSettings(get(map[string]string{"screensaver.on": "true", "screensaver.idle_minutes": "0",
		"screensaver.lock_minutes": "999", "screensaver.pass_hours": "x", "screensaver.wake": "false"}))
	if !s.On || s.IdleMin != 1 || s.LockMin != 480 || s.PassHours != 12 || s.Wake {
		t.Fatalf("Grenzen: %+v", s)
	}
	if s := parseSaverSettings(get(map[string]string{"screensaver.idle_minutes": "121", "screensaver.lock_minutes": "4"})); s.IdleMin != 120 || s.LockMin != 5 {
		t.Fatalf("Grenzen oben/unten: %+v", s)
	}
}

func TestSaverBootOffWhereNotAllowed(t *testing.T) {
	h := &Handler{}
	h.saverCache.set(saverSettings{On: true, IdleMin: 10, LockMin: 60, PassHours: 12, Wake: true})
	person := &users.User{ID: "u1", Role: "viewer"}
	sys := &users.User{ID: "u2", Role: "terminal", IsSystemUser: true}
	cases := []struct {
		name string
		u    *users.User
		page string
		path string
		d    BaseData
		on   bool
	}{
		{"Person", person, "tickets", "/tickets", BaseData{IdleMinutes: 30}, true},
		{"Systembenutzer", sys, "tickets", "/tickets", BaseData{}, false},
		{"Kurzsitzung", person, "tickets", "/tickets", BaseData{IsOverride: true}, false},
		{"Leitstand", person, "leitstand", "/leitstand", BaseData{}, false},
		{"Druck", person, "tickets", "/tickets/1?print=1", BaseData{}, false},
	}
	for _, c := range cases {
		r := withUser(httptest.NewRequest("GET", c.path, nil), c.u)
		d := c.d
		d.Page = c.page
		b := h.saverBootFor(r, &d)
		if b.On != c.on {
			t.Errorf("%s: On=%v, want %v", c.name, b.On, c.on)
		}
		if c.name == "Person" && b.Idle != 600 {
			t.Errorf("Wartezeit: %d s, want 600 (min aus 10 min und Auto-Logout 30 min)", b.Idle)
		}
	}
	d := BaseData{Page: "tickets", IdleMinutes: 5}
	if b := h.saverBootFor(withUser(httptest.NewRequest("GET", "/tickets", nil), person), &d); b.Idle != 300 || b.Lock != 3600 {
		t.Errorf("Auto-Logout kürzer: Idle %d, Lock %d", b.Idle, b.Lock)
	}
}
```

Zusätzlich (Integration) `TestSaverSettingsSaveHistory`: `POST /admin/gestaltung/schoner` mit
`on=1&idle_minutes=15` als Administrator → 303/200, `app_settings` hat `screensaver.idle_minutes = 15`, `history`
hat einen Eintrag mit `ref_type = 'screensaver'`; als Benutzer ohne `system.ui_defaults` → 403.

- [ ] **Schritt 2: Rot** – ohne Tag `-run 'TestParseSaverSettings|TestSaverBootOffWhereNotAllowed'`, mit Tag `-run TestSaverSettingsSaveHistory`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung**
  - `parseSaverSettings`: unbekannt/leer → Vorgabe, Zahlen auf die Grenzen klemmen; `saverCache` (Feld im Handler,
    `sync.Mutex`, Wert und Zeitpunkt, 60 s), `set` für Tests und nach dem Speichern.
  - `saverBootFor`: aus, wenn `!On`, Systembenutzer, `d.IsOverride`, `d.BoardVisit`, `d.Page == "leitstand"`,
    Abfrage `print=1`, Pfad mit Präfix `/global` oder `/terminal`. `Idle = min(IdleMin*60, IdleMinutes*60)` (nur
    wenn `IdleMinutes > 0`), `Lock = LockMin*60`.
  - `baseData` setzt `d.Saver = h.saverBootFor(r, &d)` am Ende; `frame_shared.gohtml` → Eintrag `"saver"` im `dict`
    von `pdh-boot`.
  - Karte `screensaver_card.gohtml` auf der Gestaltungsseite: Ein/Aus, Wartezeit, Sperre hält höchstens, Ausweis gilt
    höchstens, Bildschirm wach halten; Tabelle der Profile (Name, Abteilung, Geräte, Vorgabe) mit Anlegen/Ändern/
    Löschen – die Vorgabe zeigt kein Abteilungsfeld und keinen Löschknopf, nur „Umbenennen“ und den Hinweis „ohne
    Abteilung: zeigt nur Folien ohne Daten“; `SaverProfileSave` reicht eine mitgeschickte Abteilung an
    `updateSaverProfile` durch, der Server lehnt sie mit `errSaverDefaultDept` ab (409); Tabelle der Geräte (Name, Profil-Auswahl, zuletzt gesehen, Entfernen). Nur Werte aus `tokens.css`.
  - Gate: alle fünf Routen `gr("POST", permUIDefaults, "", false, …)` mit `gateEverywhere`. Jede Änderung
    `addHistory` mit `ref_type` `screensaver` bzw. `screensaver_profile`/`screensaver_device`.
  - Handbuch, Kapitel `admin`: Rechte `screensaver.release`, `screensaver.assign`; Kapitel `infobildschirm`:
    „So geht's: Bildschirmschoner einschalten“ und „Profil anlegen“.
- [ ] **Schritt 4: Grün** – beide Befehle plus `-run 'TestBaseInlineBudget|TestUIFilesNoTemplateSyntax|TestColorLiteralsRatchet|TestHelp'`. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner: Firmeneinstellung, Profile und Geräte unter Gestaltung"`

---

### Aufgabe 6: Schoner-Ausweis

**Files:**
- Create: `internal/web/screensaver_pass.go`
- Test: `internal/web/screensaver_pass_test.go`

**Interfaces:**
- Consumes: `h.jwtSecret`, `tokenFingerprint`, `parseSessionToken`, `middleware.Auth`.
- Produces:
```go
const saverPassCookie = "pdh_saver"
const saverPassScope = "schoner"
type saverPass struct {
	Device    string    // Kennung des Geräts oder "" = Vorgabe-Profil
	LockUser  string    // gesperrte Person ("" = abgemeldet)
	LockFP    string    // Fingerabdruck des Tokens zum Zeitpunkt der Sperre
	LockUntil time.Time // min(jetzt + Sperrfrist, Exp)
	Exp       time.Time
}
func (h *Handler) issueSaverPass(p saverPass) (string, error)
func (h *Handler) parseSaverPass(raw string) (saverPass, bool)
func (h *Handler) saverPassFrom(r *http.Request) (saverPass, bool)
func setSaverPassCookie(w http.ResponseWriter, raw string, exp time.Time)
func clearSaverPassCookie(w http.ResponseWriter)
func (p saverPass) Locked(now time.Time) bool
func (p saverPass) LockID() string // LockFP[:12], für Fenster und Protokoll
```
Claims: `scope: "schoner"`, `dev`, `lk`, `lfp`, `lku`, `exp`, `iat`, `jti` – **kein `sub`**.

- [ ] **Schritt 1: Fehlschlagender Test**

```go
func TestSaverPassNeverSession(t *testing.T) {
	h := &Handler{jwtSecret: "test-geheim"}
	now := time.Now()
	raw, err := h.issueSaverPass(saverPass{Device: "d1", LockUser: "u1", LockFP: strings.Repeat("a", 64),
		LockUntil: now.Add(time.Hour), Exp: now.Add(12 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	p, ok := h.parseSaverPass(raw)
	if !ok || p.Device != "d1" || p.LockUser != "u1" || !p.Locked(now) || p.Locked(now.Add(2*time.Hour)) || p.LockID() != "aaaaaaaaaaaa" {
		t.Fatalf("Ausweis: %+v ok=%v", p, ok)
	}
	if s := h.parseSessionToken(raw); s.problem == "" {
		t.Fatal("Ausweis als Sitzung angenommen")
	}
	// authMiddleware: als Cookie pdh_token → keine Sitzung
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
	for _, path := range []string{"/tickets", "/api/v1/tickets"} {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: raw})
		w := httptest.NewRecorder()
		h.authMiddleware(next).ServeHTTP(w, r)
		if called || w.Code == http.StatusOK {
			t.Fatalf("%s mit Ausweis als Cookie: %d", path, w.Code)
		}
	}
	// middleware.Auth: als Bearer → 401
	r := httptest.NewRequest("GET", "/api/v1/tickets", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	w := httptest.NewRecorder()
	middleware.Auth("test-geheim")(next).ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized || called {
		t.Fatalf("middleware.Auth mit Ausweis: %d", w.Code)
	}
	// abgelaufen oder fremd signiert → ungültig
	old, _ := h.issueSaverPass(saverPass{Exp: now.Add(-time.Minute)})
	if _, ok := h.parseSaverPass(old); ok {
		t.Fatal("abgelaufener Ausweis gültig")
	}
	if _, ok := (&Handler{jwtSecret: "anders"}).parseSaverPass(raw); ok {
		t.Fatal("fremde Signatur angenommen")
	}
	// Cookie: HttpOnly, SameSite=Strict, nur /schoner
	rec := httptest.NewRecorder()
	setSaverPassCookie(rec, raw, now.Add(12*time.Hour))
	c := rec.Result().Cookies()[0]
	if c.Name != "pdh_saver" || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/schoner" {
		t.Fatalf("Cookie: %+v", c)
	}
}
```

Die Aufrufform von `middleware.Auth` beim Bau aus `pkg/middleware` übernehmen (sie bekommt dort Geheimnis bzw.
Prüfer); entscheidend ist der Status 401.

- [ ] **Schritt 2: Rot** – `go test ./internal/web -run 'TestSaverPassNeverSession' -count=1`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung** – HS256 mit `h.jwtSecret`, `scope` gesetzt, ohne `sub` (damit scheitert jede
  Sitzungsprüfung zweifach: `parseSessionToken` lehnt `scope` ab, `ScopedTokenAllows` kennt nur `board-complete`).
  `parseSaverPass` verlangt `scope == "schoner"`, gültige Signatur, `exp` in der Zukunft. `LockUntil` wird beim
  Ausstellen auf `Exp` begrenzt. `Secure` am Cookie, wenn die Anfrage https ist (wie die übrigen Cookies).
- [ ] **Schritt 4: Grün** – derselbe Befehl plus `go test ./pkg/middleware -count=1`. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner: Ausweis als eigenes Token, nie als Sitzung angenommen"`

---

### Aufgabe 7: Wege unter `/schoner` (Seite, Start, Folien, Bilder)

**Files:**
- Create: `internal/web/screensaver.go`
- Modify: `internal/web/handler.go` (Gruppe `/schoner` vor `authMiddleware`-Ausnahmen, `saverPublicPath`), `internal/web/mirror.go` (`mirrorAllowedWrite`), `internal/web/perm_gate.go`
- Test: `internal/web/screensaver_routes_integration_test.go`

**Interfaces:**
- Consumes: `saverPass` (Aufgabe 6), `saverViewer`/`buildSlidesDoc` (Aufgabe 3), `defaultSaverProfile`, `h.requestOrigin(r).Zone()`, `h.sessionUser(r)`, `h.revokeRequestSession(r)`, `clearSessionCookies(w)`, `tokenFingerprint`, `currentSaverSettings`.
- Produces:
```go
func saverPublicPath(p string) bool // "/schoner", "/schoner/slides.json", "/schoner/slides/{id}/image", "/schoner/start", "/schoner/entsperren"
func (h *Handler) saverProfileFor(r *http.Request) (saverProfile, string) // Profil und Geräte-ID ("" = Vorgabe)
func (h *Handler) SaverPage(w http.ResponseWriter, r *http.Request)        // GET /schoner
func (h *Handler) SaverStart(w http.ResponseWriter, r *http.Request)       // POST /schoner/start {"gesperrt":bool}
func (h *Handler) SaverSlidesJSON(w http.ResponseWriter, r *http.Request)  // GET /schoner/slides.json
func (h *Handler) SaverSlideImage(w http.ResponseWriter, r *http.Request)  // GET /schoner/slides/{id}/image
func (h *Handler) saverSlidesChanged()                                     // leert saverDocCache
// saverDocCache: Schlüssel profilID+"|"+zone, 60 s
```

- [ ] **Schritt 1: Fehlschlagende Tests**

```go
// saverLogin: Sitzung wie nach dem Anmelden (Token aus 0.82.112).
func (e *atEnv) saverLogin(h *Handler, uid string) string {
	u, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	tok, err := h.issueSession(u, "pwd", requestOrigin{})
	e.must(err)
	return tok
}

func saverReq(method, path, body string, cookies ...*http.Cookie) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "10.20.30.5:5000" // innen
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return r
}

func cookieOf(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestSaverStartRevokesAndIssuesPass(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("ssStart", "viewer", false)
	tok := e.saverLogin(h, uid)
	w := httptest.NewRecorder()
	h.SaverStart(w, saverReq("POST", "/schoner/start", `{"gesperrt":true}`, &http.Cookie{Name: "pdh_token", Value: tok}))
	if w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	if c := cookieOf(w, "pdh_token"); c == nil || c.MaxAge >= 0 {
		t.Fatal("pdh_token nicht gelöscht")
	}
	pc := cookieOf(w, "pdh_saver")
	if pc == nil {
		t.Fatal("kein Ausweis")
	}
	p, ok := h.parseSaverPass(pc.Value)
	if !ok || p.LockUser != uid || p.LockFP != tokenFingerprint(tok) || !p.Locked(time.Now()) {
		t.Fatalf("Ausweis: %+v", p)
	}
	// Das alte Token gilt nicht mehr
	r := saverReq("GET", "/tickets", "", &http.Cookie{Name: "pdh_token", Value: tok})
	if h.sessionUser(r) != nil {
		t.Fatal("Token nach dem Start noch gültig")
	}
	// Ohne JSON (Formular einer fremden Seite) → 415
	w = httptest.NewRecorder()
	r = saverReq("POST", "/schoner/start", "", &http.Cookie{Name: "pdh_token", Value: e.saverLogin(h, uid)})
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.SaverStart(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("Formular-Start: %d, want 415", w.Code)
	}
	// Systembenutzer → 403; ausgeschaltet → 409
	sys := e.user("ssSys", "terminal", true)
	w = httptest.NewRecorder()
	h.SaverStart(w, saverReq("POST", "/schoner/start", `{}`, &http.Cookie{Name: "pdh_token", Value: e.saverLogin(h, sys)}))
	if w.Code != http.StatusForbidden {
		t.Fatalf("Systembenutzer: %d, want 403", w.Code)
	}
	e.setting("screensaver.on", "false")
	h.saverCache.clear()
	w = httptest.NewRecorder()
	h.SaverStart(w, saverReq("POST", "/schoner/start", `{}`, &http.Cookie{Name: "pdh_token", Value: e.saverLogin(h, uid)}))
	if w.Code != http.StatusConflict {
		t.Fatalf("ausgeschaltet: %d, want 409", w.Code)
	}
}

func TestSaverStartTwiceKeepsLock(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("ssTwice", "viewer", false)
	tok := e.saverLogin(h, uid)
	w := httptest.NewRecorder()
	h.SaverStart(w, saverReq("POST", "/schoner/start", `{"gesperrt":true}`, &http.Cookie{Name: "pdh_token", Value: tok}))
	pass := cookieOf(w, "pdh_saver")
	// Zweites Fenster schickt das (schon zurückgezogene) Token und den Ausweis, will „abmelden“
	w2 := httptest.NewRecorder()
	h.SaverStart(w2, saverReq("POST", "/schoner/start", `{"gesperrt":false}`, &http.Cookie{Name: "pdh_token", Value: tok}, pass))
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("zweiter Start: %d, want 401", w2.Code)
	}
	if cookieOf(w2, "pdh_saver") != nil {
		t.Fatal("zweiter Start hat den Sperr-Ausweis überschrieben")
	}
}

func TestSaverSlidesJSONNeedsPassNoCookie(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	txt := e.saverSlide(slideKindText, true, "")
	w := httptest.NewRecorder()
	h.SaverSlidesJSON(w, saverReq("GET", "/schoner/slides.json", ""))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("ohne Ausweis: %d, want 401", w.Code)
	}
	raw, _ := h.issueSaverPass(saverPass{Exp: time.Now().Add(time.Hour)})
	w = httptest.NewRecorder()
	h.SaverSlidesJSON(w, saverReq("GET", "/schoner/slides.json", "", &http.Cookie{Name: "pdh_saver", Value: raw}))
	if w.Code != http.StatusOK || len(w.Result().Cookies()) != 0 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("ETag") == "" {
		t.Fatalf("slides.json: %d Cookies=%d CC=%q", w.Code, len(w.Result().Cookies()), w.Header().Get("Cache-Control"))
	}
	if !strings.Contains(w.Body.String(), txt) {
		t.Fatal("freigegebene Textfolie fehlt")
	}
	// Gleicher Inhalt → 304
	r := saverReq("GET", "/schoner/slides.json", "", &http.Cookie{Name: "pdh_saver", Value: raw})
	r.Header.Set("If-None-Match", w.Header().Get("ETag"))
	w2 := httptest.NewRecorder()
	h.SaverSlidesJSON(w2, r)
	if w2.Code != http.StatusNotModified {
		t.Fatalf("ETag: %d, want 304", w2.Code)
	}
	// Bild einer nicht freigegebenen Folie → 404
	nf := e.saverSlide(slideKindImage, false, "")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", nf)
	r = saverReq("GET", "/schoner/slides/"+nf+"/image", "", &http.Cookie{Name: "pdh_saver", Value: raw})
	w3 := httptest.NewRecorder()
	h.SaverSlideImage(w3, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)))
	if w3.Code != http.StatusNotFound {
		t.Fatalf("Bild nicht freigegeben: %d, want 404", w3.Code)
	}
}
```

Zusätzlich ohne Tag `TestSaverRoutesWired`: `saverPublicPath` ist wahr für die fünf Pfade und falsch für
`/schoner/geraet` und `/schonerx`; `mirrorAllowedWrite("/schoner/start")` und `("/schoner/entsperren")` sind wahr,
`("/schoner/geraet")` falsch; `matchGate("POST", "/schoner/geraet")` liefert `screensaver.assign`.

- [ ] **Schritt 2: Rot** – Integration `-run 'TestSaverStart|TestSaverSlidesJSON'`, ohne Tag `-run TestSaverRoutesWired`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung**
  - Routen in `Routes()`: `r.Get("/schoner", h.SaverPage)`, `r.Post("/schoner/start", h.SaverStart)`,
    `r.Post("/schoner/entsperren", h.SaverUnlock)` (Aufgabe 8, bis dahin 501), `r.Get("/schoner/slides.json", …)`,
    `r.Get("/schoner/slides/{id}/image", …)`, `r.Get`/`r.Post("/schoner/geraet", …)` (Aufgabe 9).
    `authMiddleware` lässt `saverPublicPath` durch (wie `/login`).
  - `SaverStart`: `Content-Type` beginnt nicht mit `application/json` → 415; aus → 409; `sessionUser(r) == nil` →
    401 **ohne** Cookies anzufassen; Systembenutzer, Kurzsitzung (`isOverride`) oder Gerätesitzung → 403. Sonst:
    Fingerabdruck des `pdh_token` merken, `revokeRequestSession(r)`, `clearSessionCookies(w)`, Ausweis mit
    `Device` aus `saverProfileFor`, bei `gesperrt` `LockUser`, `LockFP`, `LockUntil`; `Exp = jetzt + PassHours`.
    Antwort `{"ok":true,"gesperrt":…}`. `authLog(r, true, "schoner-start", …)`.
  - `saverProfileFor`: Cookie `pdh_saver_device` (`<id>.<geheimnis>`) → `screensaver_devices` per
    `sha256(geheimnis)`; unbekannt → Vorgabe. `last_seen_at` höchstens alle 10 min schreiben, nie am Spiegel.
  - `SaverSlidesJSON`: ohne gültigen Ausweis 401; `zone := h.requestOrigin(r).Zone()`; Viewer mit
    `inside = zone != "aussen"`; Ergebnis aus `saverDocCache` (Schlüssel Profil|Zone, 60 s); ETag = `"` + Version +
    Hash über den ganzen Inhalt + `"`; `Cache-Control: no-store`; nie `Set-Cookie`.
  - `SaverSlideImage`: nur Bildfolien mit `active && screensaver_release`, sonst 404; Ausweis Pflicht.
  - `SaverPage`: rendert `screensaver` (Aufgabe 11; bis dahin schlichter Text), Kopf
    `Content-Security-Policy: frame-ancestors 'self'; frame-src <FrameCSP>`.
  - `mirrorAllowedWrite`: `/schoner/start`, `/schoner/entsperren` (wie `/logout`, `/login`).
  - `gateRules`: `gr("POST", permSaverAssign, "", false, "^/schoner/geraet$")`.
  - `saverSlidesChanged()` leert `saverDocCache`; Aufrufer: Speichern, Löschen, Verschieben, Freigeben von Folien.
- [ ] **Schritt 4: Grün** – beide Befehle. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner: Wege unter /schoner mit Start, Folien und Bildern"`

---

### Aufgabe 8: Entsperren

**Files:**
- Create: `internal/web/screensaver_unlock.go`
- Test: `internal/web/screensaver_unlock_integration_test.go`

**Interfaces:**
- Consumes: `checkCurrentPassword(r, u, current) authOutcome`, `checkCardAt(r, uid, method, accept authAccept) authOutcome`, `h.mirrorLoginAccept(r) authAccept`, `h.passwordChangeDue(r, u) (bool, string)`, `h.issueSession(u, amr, o) (string, error)`, `h.requestOrigin(r)`, `authLog(r, ok, method, login, userID, name, reason)`, Ausweis (Aufgabe 6), `h.sessionUser(r)`.
- Produces: `func (h *Handler) SaverUnlock(w http.ResponseWriter, r *http.Request)` an `POST /schoner/entsperren`, Body `{"art":"passwort","kennwort":"…"}` bzw. `{"art":"karte","karte":"…"}`. Antworten: 200 `{"ok":true}` (neue Cookies `pdh_token`, `pdh_user_id`, Ausweis ohne Sperre); 401 `{"msg":…}` (falsch, über `authOutcome.Text`); 409 `{"verwerfen":true}` (Sperrfrist vorbei, keine Sperre, oder gültige Sitzung vorhanden); 409 `{"msg":…}` (Kennwortwechsel fällig); 429 (Bremse).

- [ ] **Schritt 1: Fehlschlagende Tests**

```go
func (e *atEnv) saverLocked(h *Handler, uid string) (tok string, pass *http.Cookie) {
	tok = e.saverLogin(h, uid)
	w := httptest.NewRecorder()
	h.SaverStart(w, saverReq("POST", "/schoner/start", `{"gesperrt":true}`, &http.Cookie{Name: "pdh_token", Value: tok}))
	return tok, cookieOf(w, "pdh_saver")
}

func TestSaverUnlockSamePerson(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("suSame", "viewer", false)
	hash, _ := bcrypt.GenerateFromPassword([]byte("Richtig-123"), bcrypt.MinCost)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, uid, string(hash))
	_, pass := e.saverLocked(h, uid)
	unlock := func(body string, cs ...*http.Cookie) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.SaverUnlock(w, saverReq("POST", "/schoner/entsperren", body, cs...))
		return w
	}
	if w := unlock(`{"art":"passwort","kennwort":"falsch"}`, pass); w.Code != http.StatusUnauthorized {
		t.Fatalf("falsches Kennwort: %d", w.Code)
	}
	w := unlock(`{"art":"passwort","kennwort":"Richtig-123"}`, pass)
	if w.Code != http.StatusOK {
		t.Fatalf("Entsperren: %d %s", w.Code, w.Body)
	}
	nt := cookieOf(w, "pdh_token")
	if nt == nil || nt.Value == "" {
		t.Fatal("keine neue Sitzung")
	}
	if u := h.sessionUser(saverReq("GET", "/", "", nt)); u == nil || u.ID != uid {
		t.Fatal("neue Sitzung gehört nicht der gesperrten Person")
	}
	if p, ok := h.parseSaverPass(cookieOf(w, "pdh_saver").Value); !ok || p.LockUser != "" {
		t.Fatal("Ausweis nach dem Entsperren noch gesperrt")
	}
	// Derselbe Sperr-Ausweis ein zweites Mal: jetzt gibt es eine gültige Sitzung → verwerfen
	if w := unlock(`{"art":"passwort","kennwort":"Richtig-123"}`, pass, nt); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"verwerfen":true`) {
		t.Fatalf("zweites Entsperren mit Sitzung: %d %s", w.Code, w.Body)
	}
	// Ohne Sperre (abgemeldet) → verwerfen
	raw, _ := h.issueSaverPass(saverPass{Exp: time.Now().Add(time.Hour)})
	if w := unlock(`{"art":"passwort","kennwort":"Richtig-123"}`, &http.Cookie{Name: "pdh_saver", Value: raw}); w.Code != http.StatusConflict {
		t.Fatalf("ohne Sperre: %d", w.Code)
	}
	// Sperrfrist abgelaufen → verwerfen
	old, _ := h.issueSaverPass(saverPass{LockUser: uid, LockFP: "x", LockUntil: time.Now().Add(-time.Second), Exp: time.Now().Add(time.Hour)})
	if w := unlock(`{"art":"passwort","kennwort":"Richtig-123"}`, &http.Cookie{Name: "pdh_saver", Value: old}); w.Code != http.StatusConflict {
		t.Fatalf("Sperrfrist vorbei: %d", w.Code)
	}
}

func TestSaverUnlockNoPasswordAccount(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("suNoPw", "viewer", false)
	e.exec(`UPDATE users SET password_hash = '' WHERE id = $1::uuid`, uid)
	_, pass := e.saverLocked(h, uid)
	for _, body := range []string{`{"art":"passwort","kennwort":""}`, `{"art":"passwort","kennwort":"egal"}`} {
		w := httptest.NewRecorder()
		h.SaverUnlock(w, saverReq("POST", "/schoner/entsperren", body, pass))
		if w.Code == http.StatusOK || cookieOf(w, "pdh_token") != nil {
			t.Fatalf("Konto ohne Kennwort entsperrt mit %s: %d", body, w.Code)
		}
	}
}

func TestSaverUnlockCardOtherPerson(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	locked := e.user("suCardA", "viewer", false)
	other := e.user("suCardB", "viewer", false)
	e.exec(`UPDATE users SET rfid_uid = 'KARTE-B-`+e.sfx+`' WHERE id = $1::uuid`, other)
	_, pass := e.saverLocked(h, locked)
	h.authNetsFn = func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("10.20.30.0/24")} } // Kartennetz
	w := httptest.NewRecorder()
	h.SaverUnlock(w, saverReq("POST", "/schoner/entsperren", `{"art":"karte","karte":"KARTE-B-`+e.sfx+`"}`, pass))
	if w.Code == http.StatusOK || cookieOf(w, "pdh_token") != nil {
		t.Fatalf("fremde Karte entsperrt: %d", w.Code)
	}
}
```

Spalte der Karte (`rfid_uid`) und Form von `authNetsFn` beim Bau aus 0.82.112 übernehmen; der Test verlangt nur:
fremde Karte → kein 200, kein Token.

- [ ] **Schritt 2: Rot** – Integration `-run 'TestSaverUnlock'`. Erwartet: FAIL (501 aus dem Platzhalter).
- [ ] **Schritt 3: Umsetzung** (Reihenfolge ist Teil der Sicherheit)
  1. `Content-Type` JSON, sonst 415. Ausweis gültig und `Locked(now)`, sonst 409 `{"verwerfen":true}`.
  2. `h.sessionUser(r) != nil` → 409 `{"verwerfen":true}` (Kontowechsel in einem anderen Fenster).
  3. Person laden (`users.GetByID(p.LockUser)`), inaktiv → 409 `{"verwerfen":true}`.
  4. `art == "passwort"`: `u.PasswordHash == ""` → `authLog(…, false, "schoner-entsperren", …, "konto ohne kennwort")`
     und 401 mit dem Text für ein falsches Kennwort; sonst `out := h.checkCurrentPassword(r, u, kennwort)`; danach
     `h.mirrorLoginAccept(r)(u)` prüfen (Spiegel wie beim Anmelden).
  5. `art == "karte"`: `out := h.checkCardAt(r, karte, "karte", accept)` mit
     `accept := func(c *users.User) (bool, string) { if c.ID != u.ID { return false, "andere person" }; return h.mirrorLoginAccept(r)(c) }`.
  6. `out.Blocked()` → 429; `!out.OK` → 401 `{"msg": out.Text(lang)}`.
  7. `passwordChangeDue` → 409 `{"msg":…}` (Wechsel nur über die Anmeldeseite).
  8. `tok, err := h.issueSession(u, amr, h.requestOrigin(r))` (`amr` `pwd` bzw. `card`); Cookies wie `LoginPost`;
     Ausweis neu ohne Sperre, gleiches `Device` und `Exp`; `authLog(r, true, "schoner-entsperren", …)`.
- [ ] **Schritt 4: Grün** – derselbe Befehl plus `-run 'TestLogin|TestAuthCheck'`. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner: Entsperren nur durch dieselbe Person, neue Anmeldung"`

---

### Aufgabe 9: Gerät zuordnen

**Files:**
- Create: `internal/web/screensaver_device.go`, `web/templates/saver_device.gohtml`
- Modify: `internal/web/handler.go` (Routen), `internal/web/nav.go` (Eintrag `saver-device`), `internal/web/ribbon.go` (Menü „Oberfläche“), `internal/web/page_templates.go` (`"saver-device": tplEinst`), `internal/web/perm_gate.go` (`recordDeptQuery` für `screensaver_profile`), `web/templates/help.gohtml` (`data-pages` von `infobildschirm` um `saver-device`), `web/i18n/*.json`
- Test: `internal/web/screensaver_device_integration_test.go`

**Interfaces:**
- Consumes: `h.hasPermRec(r, perm, refType, id)`, `h.requestOrigin(r).Zone()`, `listSaverProfiles`, `saverProfileFor`.
- Produces:
```go
const permSaverAssign = "screensaver.assign"
const saverDeviceCookie = "pdh_saver_device"
func (h *Handler) SaverDevicePage(w http.ResponseWriter, r *http.Request) // GET /schoner/geraet
func (h *Handler) SaverDeviceSave(w http.ResponseWriter, r *http.Request) // POST /schoner/geraet (profile_id, name)
// recordDeptQuery["screensaver_profile"] = SELECT department_id FROM screensaver_profiles WHERE id = $1
```

- [ ] **Schritt 1: Fehlschlagender Test**

```go
func TestSaverDeviceAssign(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("sdAdm", "admin", false)
	d, fremd := e.dept("SDDept"), e.dept("SDFremd")
	mine, err := h.createSaverProfile(e.ctx, "SD mein "+e.sfx, d, admin)
	e.must(err)
	other, err := h.createSaverProfile(e.ctx, "SD fremd "+e.sfx, fremd, admin)
	e.must(err)
	ohne, err := h.createSaverProfile(e.ctx, "SD ohne "+e.sfx, "", admin)
	e.must(err)
	for _, p := range []saverProfile{mine, other, ohne} {
		p := p
		t.Cleanup(func() {
			e.exec(`DELETE FROM screensaver_devices WHERE profile_id = $1::uuid`, p.ID)
			_ = h.deleteSaverProfile(context.Background(), p.ID, admin)
		})
	}
	meister := e.user("sdMeister", "viewer", false)
	e.grant(meister, "screensaver.assign", d, true)
	e.warm()
	mu, _ := h.users.GetByID(e.ctx, meister)
	save := func(profile, addr string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/schoner/geraet", strings.NewReader(url.Values{"profile_id": {profile}, "name": {"PC Meisterbüro"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = addr
		w := httptest.NewRecorder()
		h.SaverDeviceSave(w, withUser(r, mu))
		return w
	}
	w := save(mine.ID, "10.20.30.5:5000")
	c := cookieOf(w, "pdh_saver_device")
	if w.Code >= 400 || c == nil || !c.HttpOnly || c.Path != "/schoner" || c.MaxAge < 399*24*3600 {
		t.Fatalf("Zuordnen: %d Cookie %+v", w.Code, c)
	}
	parts := strings.SplitN(c.Value, ".", 2)
	sum := sha256.Sum256([]byte(parts[1]))
	if n := mustInt(e, `SELECT count(*) FROM screensaver_devices WHERE id = $1::uuid AND profile_id = $2::uuid AND secret_hash = $3 AND created_by = $4::uuid`,
		parts[0], mine.ID, hex.EncodeToString(sum[:]), meister); n != 1 {
		t.Fatal("Geräteeintrag fehlt oder Geheimnis im Klartext")
	}
	if w := save(mine.ID, "192.0.2.1:5000"); w.Code != http.StatusForbidden {
		t.Fatalf("von außen: %d, want 403", w.Code)
	}
	if w := save(other.ID, "10.20.30.5:5000"); w.Code != http.StatusForbidden {
		t.Fatalf("Profil fremder Abteilung: %d, want 403", w.Code)
	}
	if w := save(ohne.ID, "10.20.30.5:5000"); w.Code != http.StatusForbidden {
		t.Fatalf("Profil ohne Abteilung ohne Recht überall: %d, want 403", w.Code)
	}
	// Das Geräte-Cookie wählt das Profil, gibt aber keine Sitzung
	r := saverReq("GET", "/tickets", "", c)
	if h.sessionUser(r) != nil {
		t.Fatal("Geräte-Cookie als Anmeldung angenommen")
	}
	if p, dev := h.saverProfileFor(saverReq("GET", "/schoner/slides.json", "", c)); p.ID != mine.ID || dev != parts[0] {
		t.Fatalf("Profil über Cookie: %s/%s", p.ID, dev)
	}
}
```

- [ ] **Schritt 2: Rot** – Integration `-run 'TestSaverDeviceAssign'`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung**
  - Routen hinter `authMiddleware` (nicht in `saverPublicPath`); Gate (Aufgabe 7) prüft `screensaver.assign`
    irgendwo, der Handler die Abteilung des gewählten Profils: `hasPermRec(r, permSaverAssign,
    "screensaver_profile", id)`; Profil ohne Abteilung nur mit `h.stockPermAll(r, permSaverAssign)`.
  - Zone ≠ `innen`/`server` → 403 „Zuordnen nur aus dem Firmennetz“.
  - Geheimnis 32 Byte aus `crypto/rand`, Base64-URL; in der Datenbank nur `hex(sha256)`; ein vorhandenes gültiges
    Geräte-Cookie wird umgehängt (Profil und Name ändern) statt doppelt angelegt.
  - Seite `saver_device.gohtml` (Vorlage Einstellungen): jetziges Profil, Auswahl nur der erlaubten Profile, Name,
    Hinweis „Gilt nur für diesen Browser auf diesem PC“. Menüband „Oberfläche“: Eintrag „Bildschirmschoner dieses
    Geräts“ mit `can(permSaverAssign)`; `navDefs` Eintrag in Gruppe admin.
  - Handbuch: „So geht's: Gerät zuordnen“ im Kapitel `infobildschirm`.
- [ ] **Schritt 4: Grün** – derselbe Befehl plus ohne Tag `-run 'TestHelpCoversAllPages|TestHelpChaptersMatch|TestEveryPageExactlyOneTemplate|TestFrameHasWizards'`. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner: Browser einem Profil zuordnen"`

---

### Aufgabe 10: Player nach `pdh-slides.js` auslagern

**Files:**
- Create: `web/static/ui/pdh-slides.js`, `web/static/ui/pdh-slides.css`, `internal/web/slide_player_test.go`
- Modify: `web/static/terminal.js` (Folienschau ab ca. Zeile 1037 und Helfer 38–310 durch `pdhSlides.mount` ersetzen), `web/templates/terminal.gohtml` (Folien-CSS ca. 129–260 entfernen, `<link>`/`<script>` mit `uiURL` vor `terminal.js`), Tests, die Player-Code in `terminal.js` suchen (`setup_report_test.go`, `terminal_aufgaben_test.go`, `terminal_global_test.go`, `terminal_page_test.go`, `terminal_plan_test.go`, `terminal_slides_website_test.go`, `terminal_leiste_test.go`), `internal/web/testdata/color_literals.txt`

**Interfaces:**
- Produces (JS, Funktionen im IIFE mit zwei Leerzeichen eingerückt, damit `extractJSFuncs` sie findet):
```js
// window.pdhSlides.mount(stage, opts) -> { load(keep), next(), stop() }
// opts: { url, interactive, onTap(item), onStatus(text), onData(doc), onOffline(bool) }
//   nextSlideIndex, slideDurationMs, websiteFrameUrl, showableIndex, isSwipeLeft, pie* – unverändert übernommen
```
- Go-Testhilfe: `func slidePlayerSource(t *testing.T) []byte` (liest `web/static/ui/pdh-slides.js` und `web/static/terminal.js` hintereinander).

- [ ] **Schritt 1: Fehlschlagender Test**

```go
func TestSlidePlayerShared(t *testing.T) {
	src := slidePlayerSource(t)
	harness := extractJSFuncs(t, src, "nextSlideIndex", "slideDurationMs", "showableIndex") + `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
eq(nextSlideIndex(0, 3), 1, 'weiter');
eq(nextSlideIndex(2, 3), 0, 'Umlauf');
eq(slideDurationMs({duration: 0}), 10000, 'Vorgabe 10 s');
eq(slideDurationMs({duration: 25}), 25000, '25 s');
eq(showableIndex([{kind:'vorgaenge', faults:[], tickets:[]}, {kind:'text'}], 0), 1, 'leere Folie übersprungen');
if (out.length) console.log(out.join('\n'));`
	runNode(t, harness)
	ui := readStatic(t, "../../web/static/ui/pdh-slides.js")
	if !strings.Contains(ui, "window.pdhSlides") || !strings.Contains(ui, "mount") {
		t.Fatal("pdhSlides.mount fehlt")
	}
	term := readStatic(t, "../../web/static/terminal.js")
	if strings.Contains(term, "function nextSlideIndex") || !strings.Contains(term, "pdhSlides.mount(") {
		t.Fatal("terminal.js hat den Player noch selbst")
	}
	page := readStatic(t, "../../web/templates/terminal.gohtml")
	if !strings.Contains(page, `uiURL "pdh-slides.js"`) || !strings.Contains(page, `uiURL "pdh-slides.css"`) {
		t.Fatal("Terminal bindet den Player nicht ein")
	}
}
```

Erwartungswerte der drei Helfer beim Bau aus dem heutigen Verhalten in `terminal.js` abschreiben (den Test zuerst
gegen die alte Datei laufen lassen); die Zusicherung ist „gleiches Verhalten“, nicht neue Werte.

- [ ] **Schritt 2: Rot** – `go test ./internal/web -run 'TestSlidePlayerShared' -count=1`. Erwartet: FAIL („pdhSlides.mount fehlt“).
- [ ] **Schritt 3: Umsetzung** – Player-Code wörtlich verschieben; was am Terminal hängt (Zwischenspeicher
  `cachePayload`, Ausfall-Anzeige, Antippen einer Vorgangszeile, Leerlauf-Rückkehr) bleibt in `terminal.js` und kommt
  über `opts`. Texte über `window.pdhT ? pdhT(s) : s`. `pdh-slides.css` mit Variablen aus `tokens.css`; Farbwerte,
  die heute inline stehen, durch Tokens ersetzen. Die `pie*`-Funktionen bleiben Zeichen für Zeichen gleich zu
  `setup_report.gohtml` (bestehender Test). Alle Tests der Liste lesen über `slidePlayerSource(t)`.
  Danach `PDH_COLOR_BASELINE_UPDATE=1 go test ./internal/web -run TestColorLiteralsRatchet`.
- [ ] **Schritt 4: Grün** – `go test ./internal/web -run 'TestSlidePlayerShared|TestTerminal|TestSetupReport|TestWebsiteFrame|TestUIFilesNoTemplateSyntax|TestColorLiteralsRatchet' -count=1`. Erwartet: PASS; das Terminal im Browser (lokal, `?modus=schoner` und Infobildschirm) zeigt dieselben Folien.
- [ ] **Schritt 5: Commit** – `git commit -m "Infobildschirm: Player nach pdh-slides.js ausgelagert (Terminal unverändert)"`

---

### Aufgabe 11: Schoner-Seite

**Files:**
- Create: `web/templates/screensaver.gohtml`, `web/static/ui/pdh-schoner.js`, `internal/web/screensaver_page_test.go`
- Modify: `internal/web/screensaver.go` (`SaverPage` rendert die Vorlage)

**Interfaces:**
- Consumes: `pdhSlides.mount` (Aufgabe 10), `/schoner/slides.json`, `/schoner/entsperren`.
- Produces: Vorlage `screensaver` mit eigenem Kopf (`data-style`, `data-theme`, Fiori-Variante) und kleinem
  `pdh-boot` `{locked, lockName, lockUntil, pass, layer, wake, t}`; JS-Funktionen
```js
  function wakeAllowed(proto, battery, hasPass)   // https, nicht Akku ohne Ladung, Ausweis gültig
  function swallowWake(state, ev, now)            // -> { state, swallow }  state: 'schau' | 'wach' | 'dialog'
// postMessage an die Elternseite (nur bei layer): {pdhSaver:'entsperrt'} | {pdhSaver:'andere'} | {pdhSaver:'verwerfen'}
```

- [ ] **Schritt 1: Fehlschlagende Tests**

```go
func TestSaverWakeSwallow(t *testing.T) {
	src := []byte(readStatic(t, "../../web/static/ui/pdh-schoner.js"))
	harness := extractJSFuncs(t, src, "swallowWake", "wakeAllowed") + `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
let r = swallowWake({phase:'schau', since:0}, {type:'keydown', key:'Enter'}, 1000);
eq(r.swallow, true, 'Enter weckt nur'); eq(r.state.phase, 'wach', 'danach wach');
r = swallowWake(r.state, {type:'click'}, 1300);
eq(r.swallow, true, 'Klick 300 ms nach dem Aufwecken verschluckt');
r = swallowWake(r.state, {type:'keydown', key:'Enter'}, 1350);
eq(r.swallow, true, 'Enter 350 ms danach verschluckt');
r = swallowWake(r.state, {type:'click'}, 1500);
eq(r.swallow, false, 'Klick nach 400 ms zählt');
r = swallowWake({phase:'schau', since:0}, {type:'pointermove', dx:4, dy:3}, 1000);
eq(r.swallow, true, 'kleine Bewegung'); eq(r.state.phase, 'schau', 'unter 10 px kein Aufwecken');
eq(wakeAllowed('https:', {charging:false, level:0.5}, true), false, 'Akku ohne Ladung');
eq(wakeAllowed('http:', null, true), false, 'nur https');
eq(wakeAllowed('https:', null, true), true, 'Netzteil oder unbekannt');
eq(wakeAllowed('https:', {charging:true}, false), false, 'ohne Ausweis');
if (out.length) console.log(out.join('\n'));`
	runNode(t, harness)
}

func TestSaverPageRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	out := renderPage(t, tmpl, "screensaver", saverPageData{Style: "fiori", Theme: "dark", Locked: true, LockName: "<b>Prüfperson</b>", Layer: true})
	for _, want := range []string{`data-style`, `id="g-stage"`, `pdh-slides.js`, `pdh-schoner.js`, `&lt;b&gt;Prüfperson&lt;/b&gt;`, `autocomplete="current-password"`} {
		if !strings.Contains(out, want) {
			t.Errorf("fehlt: %s", want)
		}
	}
	if strings.Contains(out, "<b>Prüfperson</b>") {
		t.Error("Name nicht maskiert")
	}
}
```

- [ ] **Schritt 2: Rot** – `go test ./internal/web -run 'TestSaverWakeSwallow|TestSaverPageRender' -count=1`. Erwartet: FAIL (Datei fehlt).
- [ ] **Schritt 3: Umsetzung**
  - `saverPageData{Style, Theme, Locked bool, LockName string, LockUntil int64, Pass bool, Layer bool, Wake bool, Lang string}`.
  - Ohne Ausweis: Uhr und Logo, keine Abfrage. Mit Ausweis: `pdhSlides.mount(stage, {url:'/schoner/slides.json', interactive:false})`.
  - Aufwecken: erste Eingabe (Taste, Klick, Tippen, Bewegung über 10 px) nur `preventDefault` + `stopPropagation` in
    der Einfangphase; abgemeldet → `location.href = '/login'` (bei `layer` über `postMessage` `verwerfen`, die
    Elternseite geht zur Anmeldung); gesperrt → Dialog „Gesperrt – <Name>“ mit Kennwortfeld, Knopf „Entsperren“,
    „Mit Karte“ (nur wenn der Ausweis es erlaubt) und „Als andere Person anmelden“ (fragt „Nicht gespeicherte
    Eingaben von <Name> werden verworfen“). Klicks und Enter innerhalb von 400 ms nach dem Aufwecken zählen nicht.
  - Entsperren: `fetch('/schoner/entsperren', {method:'POST', headers:{'Content-Type':'application/json'}})`;
    200 → `postMessage({pdhSaver:'entsperrt'}, location.origin)`; 409 `verwerfen` → wie Sperrfrist vorbei.
  - Sperrfrist: Zeitgeber bis `lockUntil`, danach `verwerfen`.
  - Wach halten: `navigator.wakeLock.request('screen')` nur bei `wakeAllowed(location.protocol, battery, pass)`,
    lösen bei Ende der Schau, Ablauf des Ausweises oder `levelchange`/`chargingchange` auf Akku.
  - Fiori- und Fluent-Regeln nur mit Token-Variablen; Größe 320–1366 px.
- [ ] **Schritt 4: Grün** – derselbe Befehl plus `-run 'TestUIFilesNoTemplateSyntax|TestColorLiteralsRatchet'`. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner: Seite mit Folienschau, Aufwecken und Sperrdialog"`

---

### Aufgabe 12: `pdh-saver.js` in beiden Rahmen

**Files:**
- Create: `web/static/ui/pdh-saver.js`, `internal/web/screensaver_saver_test.go`
- Modify: `web/templates/widgets/frame_shared.gohtml` (Skriptzeile in `ui-scripts`), `web/static/ui/pdh-app.js` (Auto-Logout ca. 230–287 und „Anmeldung abgelaufen“ ca. 1148 überspringen, wenn `PDH_BOOT.saver.on`), `web/static/ui/pdh-edit.js`, `pdh-stocktake.js`, `pdh-book.js`, `pdh-upload.js`, `web/templates/ms_doc.gohtml` (je ein Eintrag in `window.pdhDirtyChecks`), `web/static/ui/pdh-chat-sidebar.js` (Strom über die Hülle), Goldens des klassischen Rahmens (nur die Skriptzeile), `web/templates/help.gohtml` (Kasten für alle), `widgets/help_figures.gohtml` (Skizze), `web/i18n/*.json`

**Interfaces:**
- Consumes: `PDH_BOOT.saver {on, idle, wake, lock}`, `/schoner/start`, `/api/admin-tools/active`, Nachrichten aus Aufgabe 11.
- Produces:
```js
  function saverFieldDirty(el)                 // Feld weicht vom geladenen Stand ab (ohne Suche/Filter/GET/data-saver-ignore)
  function saverDecide(answers, waitedMs, expected) // -> 'sperren' | 'abmelden'; fehlt eine Antwort nach 2000 ms: 'sperren'
  function saverLeader(ids, me)                // kleinste Kennung führt
// global: window.pdhSaverDirty(), window.pdhDirtyChecks = [] (Funktionen, die true/false liefern)
// Kanal "pdh-saver": {t:'aktiv', id, at} | {t:'frage', id, q} | {t:'antwort', q, dirty} | {t:'start', gesperrt} | {t:'ende', grund}
```

- [ ] **Schritt 1: Fehlschlagende Tests**

```go
func TestSaverDecideAndDirty(t *testing.T) {
	src := []byte(readStatic(t, "../../web/static/ui/pdh-saver.js"))
	harness := extractJSFuncs(t, src, "saverFieldDirty", "saverDecide", "saverLeader") + `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
const f = (o) => Object.assign({type:'text', value:'', defaultValue:'', form:{method:'post'}, dataset:{}, closest:()=>null}, o);
eq(saverFieldDirty(f({value:'neu'})), true, 'geändertes Textfeld');
eq(saverFieldDirty(f({value:'x', defaultValue:'x'})), false, 'unverändert');
eq(saverFieldDirty(f({type:'search', value:'neu'})), false, 'Suchfeld');
eq(saverFieldDirty(f({value:'neu', form:{method:'get'}})), false, 'Filterformular (GET)');
eq(saverFieldDirty(f({value:'neu', dataset:{saverIgnore:''}})), false, 'data-saver-ignore');
eq(saverFieldDirty(f({type:'checkbox', checked:true, defaultChecked:false})), true, 'Haken');
eq(saverFieldDirty(f({type:'hidden', value:'b', dataset:{initial:'a'}})), true, 'Auswahl mit data-initial');
eq(saverDecide([{dirty:false},{dirty:false}], 2000, 2), 'abmelden', 'alle gespeichert');
eq(saverDecide([{dirty:false},{dirty:true}], 500, 2), 'sperren', 'ein Fenster ungespeichert');
eq(saverDecide([{dirty:false}], 2000, 2), 'sperren', 'ein Fenster antwortet nicht binnen 2 s');
eq(saverLeader(['b','a','c'], 'a'), true, 'kleinste Kennung führt');
eq(saverLeader(['b','a'], 'b'), false, 'andere folgt');
if (out.length) console.log(out.join('\n'));`
	runNode(t, harness)
}

// Wächter: Jedes Skript mit eigenem „nicht gespeichert“-Merker trägt sich in pdhDirtyChecks ein.
func TestDirtyMarkersRegistered(t *testing.T) {
	marker := regexp.MustCompile(`beforeunload|returnValue|dirty\s*[:=]|\bunsaved\b|unklar`)
	files, _ := filepath.Glob("../../web/static/ui/*.js")
	tpls, _ := filepath.Glob("../../web/templates/*.gohtml")
	for _, f := range append(files, tpls...) {
		b := readStatic(t, f)
		if strings.HasSuffix(f, "pdh-saver.js") || !marker.MatchString(b) {
			continue
		}
		if !strings.Contains(b, "pdhDirtyChecks") {
			t.Errorf("%s hat einen eigenen Merker, aber keinen Eintrag in pdhDirtyChecks", filepath.Base(f))
		}
	}
}

func TestSaverScriptInBothFrames(t *testing.T) {
	for _, page := range []string{"base", "frame"} {
		if src := withUIScripts(t, page); !strings.Contains(src, "pdh-saver.js") {
			t.Errorf("%s: pdh-saver.js nicht eingebunden", page)
		}
	}
	if v := bootValue(t, "base", "saver"); v == "" {
		t.Error("pdh-boot ohne saver")
	}
}
```

`expected` ist die Zahl der Fenster, die sich in den letzten 10 s über den Kanal gemeldet haben.

- [ ] **Schritt 2: Rot** – `go test ./internal/web -run 'TestSaverDecideAndDirty|TestDirtyMarkersRegistered|TestSaverScriptInBothFrames' -count=1`. Erwartet: FAIL.
- [ ] **Schritt 3: Umsetzung**
  - Nur aktiv bei `PDH_BOOT.saver.on` und nicht in eingebetteten Fenstern (`window.top !== window`).
  - Bedienung: `pointermove` über 10 px seit der letzten Stelle, `pointerdown`, `keydown`, `wheel`, `scroll`,
    `input`, `focusin` in einem `iframe` eines Dienstes; jede Bedienung sendet höchstens alle 5 s `aktiv` über den
    Kanal. Zeitgeber je Fenster; nur der Anführer (`saverLeader`) entscheidet beim Ablauf.
  - Nicht anspringen bei `document.fullscreenElement`, laufendem `video`/`audio`, laufendem Ziehen
    (`dragstart` bis `dragend`, Board-Ziehen), offenem Druck (`beforeprint` bis `afterprint`). Vor dem Start einmal
    `GET /api/admin-tools/active` (wie der bisherige Auto-Logout); aktiv → neu zählen.
  - Ablauf: `frage` an alle, 2 s sammeln, `saverDecide`; `POST /schoner/start` mit JSON; 200 → `start` an alle;
    401 (schon abgemeldet) → nur Ebene zeigen, nichts verwerfen.
  - Jedes Fenster bei `start`: `window.__pdhStreams` (Hülle um `EventSource`, angelegt von `pdh-saver.js` vor den
    übrigen Skripten) schließen, `htmx:beforeRequest` abbrechen, `pdh-app.js`-Probe ruhen, `<body>`-Kinder `inert`,
    Ebene `<div class="pdh-saver-layer"><iframe src="/schoner?ebene=1"></div>`; nicht gesperrt → nach 0 ms
    `location.replace('/schoner')`.
  - `message` vom Rahmen (nur `ev.origin === location.origin` und `ev.source` = Rahmen): `entsperrt` → Ebene weg,
    `inert` weg, Fokus zurück, `ende` an alle, Live-Verbindungen neu (Chat-Seitenleiste baut den Strom selbst neu
    auf; Fachseiten mit eigenem Strom zeigen in der Statusleiste „Live-Anzeige nach Neuladen wieder aktiv“);
    `andere`/`verwerfen` → `location.replace('/login')`.
  - Kontowechsel: `storage`-Ereignis gibt es nicht für Cookies – stattdessen sendet die Anmeldeseite nach Erfolg
    `ende` mit `grund:'anmeldung'` über den Kanal (Zeile in `login.gohtml`), alle gesperrten Fenster verwerfen.
  - `pdhSaverDirty()`: `pdhEdit.dirty()`, `saverFieldDirty` über alle Formularfelder, offene Assistenten
    (`.wizard[open]`, `dialog[open] form`) mit geänderten Feldern, `pdhDirtyChecks.some(f => f())`; Fehler → true.
  - Einträge `window.pdhDirtyChecks.push(…)` in `pdh-edit.js`, `pdh-stocktake.js`, `pdh-book.js` (Buchung läuft oder
    „unklar“), `pdh-upload.js` (Hochladen läuft), `ms_doc.gohtml`.
  - `pdh-app.js`: Auto-Logout und Hinweis „Anmeldung abgelaufen“ nur, wenn `!(PDH_BOOT.saver && PDH_BOOT.saver.on)`.
  - Goldens des klassischen Rahmens mit `PDH_GOLDEN_UPDATE=1` erneuern; der Unterschied ist genau die Skriptzeile
    (im Commit nennen).
  - Handbuch: Kasten für alle (Wortlaut aus Entwurf 5.11) im Kapitel `infobildschirm` und als Hinweis im Kapitel zur
    Anmeldung; Skizze „Bildschirmschoner“ in `help_figures.gohtml` (Folienschau mit Sperrdialog).
- [ ] **Schritt 4: Grün** – ohne Tag `go test ./internal/web -run 'TestSaver|TestDirtyMarkers|TestClassicTopbarUnchanged|TestClassicWorkContentUnchanged|TestBaseInlineBudget|TestUIFilesNoTemplateSyntax|TestHelp' -count=1`. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner: Leerlauf in beiden Rahmen, Sperre bei nicht gespeicherter Arbeit"`

---

### Aufgabe 13: Abschluss

**Files:**
- Modify: `VERSION`, `CHANGELOG.md`, `web/templates/help.gohtml` (Restkapitel), `AGENTS.md` (offener Punkt)

- [ ] **Schritt 1: Version und Änderungsprotokoll** – `git show origin/main:VERSION` prüfen; ist 0.82.112 dort, wird
  `VERSION` 0.82.113 (sonst nächste freie Korrekturversion) und oben in `CHANGELOG.md`:

```markdown
## [0.82.113] – JJJJ-MM-TT

### Neu
- Bildschirmschoner: Nach einer einstellbaren Zeit ohne Bedienung zeigt das PDH die freigegebenen Folien des Infobildschirms – in der installierten App und im Browser.
- Die Firma legt unter Verwaltung → Gestaltung Bildschirmschoner-Profile mit Abteilung an; ein PC wird unter Ansicht › Oberfläche einem Profil zugeordnet.
- Auf der Seite „Infobildschirm“ wird jede Folie einzeln für den Bildschirmschoner freigegeben; nach dem Update ist keine freigegeben.

### Sicherheit
- Springt der Bildschirmschoner an, ist die Person abgemeldet; mit nicht gespeicherten Eingaben wird das Fenster gesperrt und nur dieselbe Person kann es wieder öffnen.
- Der Bildschirmschoner zeigt nur freigegebene Folien der Abteilung seines Profils samt Unterabteilungen, außerhalb des Firmennetzes nur Folien ohne Daten.
- Neue Rechte „Folien für den Bildschirmschoner freigeben“ und „Browser einem Bildschirmschoner-Profil zuordnen“, vergeben an die Rollen, die Folien bzw. die Gestaltung schon bearbeiten durften.
```

- [ ] **Schritt 2: Handbuch-Rest** – Kapitel `infobildschirm` Abschnitt „Bildschirmschoner“ vollständig (einschalten,
  Profil anlegen, Gerät zuordnen, Folien freigeben, was die Person sieht, Wach halten verschiebt Bildschirm-Aus und
  zeitgesteuerte Windows-Sperre); Kapitel `admin` mit beiden Rechten; Kasten für alle aus Entwurf 5.11.
  `TestChangelogMatchesVersion`, `TestHelpCoversAllPages`, `TestHelpChaptersMatch` grün.
- [ ] **Schritt 3: AGENTS.md** – neuen offenen Punkt „0.82.113 Bildschirmschoner Weg 1“ (Branch, Migration,
  Rechte, Prüfstand, Offen: Abnahme in der installierten App, Weg 2 als 0.82.114) eintragen, „Stand“ der Liste anpassen.
- [ ] **Schritt 4: Voller Lauf**

```powershell
& 'C:\Program Files\Git\bin\bash.exe' -lc "cd /d/pdh-schoner && export PDH_TEST_DSN='postgres://pdh:lab-pdh-test@127.0.0.1:54330/pdh_test?sslmode=disable' && go vet ./... && go vet -tags integration ./... && go test ./... -count=1 -timeout 30m && go test -tags integration ./... -count=1 -timeout 30m"
```
Erwartet: grün bis auf die in AGENTS.md als bekannt rot geführten Tests (Liste vorher und nachher vergleichen).

- [ ] **Schritt 5: Browserprüfung lokal** (Edge über `playwright-core`, Labor-Datenbank, Schoner ein mit Wartezeit
  1 min): beide Rahmen; Fiori und Fluent, hell und dunkel; 320, 390, 768, 1024, 1366 px; 120 und 160 %:
  1. Formular halb ausfüllen → Schoner sperrt → Enter wird verschluckt → Kennwort → Eingaben stehen noch da.
  2. „Als andere Person anmelden“ → Nachfrage → Anmeldeseite, Eingaben weg.
  3. Nichts geändert → abgemeldet, Folienschau als ganze Seite, Eingabe → Anmeldeseite.
  4. Zwei Fenster, eines mit Eingaben → beide gesperrt; Anmeldung im dritten Fenster → Sperre endet überall.
  5. Profil mit Abteilung: nur freigegebene Folien, nur Daten der Abteilung samt Unterabteilung; Vorgabe-Profil:
     nur Bild/Text/Website.
  6. Terminal (`?modus=schoner`, Infobildschirm) zeigt dieselben Folien wie vor dem Umbau.
  Keine Konsolenfehler, kein Überlauf, Uhr und Benutzermenü ganz sichtbar; Testdaten entfernen.
- [ ] **Schritt 6: Commit** – `git commit -m "Bildschirmschoner Weg 1: Version, Änderungsprotokoll, Handbuch (0.82.113)"`

---

## Festlegungen beim Planen

1. **Testdatenbank** `pdh_test` (Labor); Tests ohne `PDH_TEST_DSN` werden übersprungen.
2. **Rolle `bildschirmschoner`** (eingebaut, Stufe 0, ohne Rollenrechte): Die Schoner-Benutzer bekommen ihre Rechte
   nur als Einzelrechte mit Abteilung; so kann keine Rollenänderung ihnen ein Recht überall geben.
3. **Kennwort-Hash `'!'`** für Schoner-Benutzer: passt zu keinem bcrypt-Hash und ist nicht leer (leer würde
   `checkCurrentPassword` als „ohne Kennwort“ werten). E-Mail `…@schoner.invalid`.
4. **Abteilungswechsel eines Profils:** alle Erlaubnisse wandern in die neue Abteilung; eine von Hand gesetzte
   Eingrenzung auf eine Unterabteilung geht dabei verloren, Verbote bleiben. Ohne Abteilung werden die Erlaubnisse
   gelöscht.
5. **Vom Anwender entschieden (05.12.2026):** Die Vorgabe „Allgemein“ hat **immer keine Abteilung** – kein Feld
   dafür, der Server lehnt eine Abteilung ab (`errSaverDefaultDept`, Test in Aufgabe 2); umbenennen ja, löschen
   nein. Nicht zugeordnete Geräte zeigen damit nur Folien ohne Daten.
6. **`is_global` einer Abteilung erweitert den Schoner nicht**; `DeptLimit` = aktive Profil-Abteilung samt aktiven
   Unterabteilungen (Tiefe 50).
7. **Leere Datenfolien entfallen** beim Schoner (eine Vorgänge-Folie ohne erlaubte Anlage zeigt nicht „0 offen“);
   Terminals behalten ihr heutiges Verhalten.
8. **Vom Anwender entschieden (05.12.2026):** **Neue Folien starten unfreigegeben**, auch wenn der Anlegende das Freigabe-Recht hat; **Speichern ohne
   Freigabe-Recht nimmt die Freigabe zurück** (sonst könnte jemand eine freigegebene Folie mit anderem Inhalt füllen).
9. **Wartezeit im Browser = min(Schoner-Wartezeit, Auto-Logout)**; bei eingeschaltetem Schoner übernimmt er den
   Auto-Logout (dessen Ausnahme für Admin-Werkzeuge bleibt), `pdh-app.js` zeigt dann kein „Anmeldung abgelaufen“.
10. **`POST /schoner/start` verlangt JSON** (Schutz gegen Abmelden durch fremde Seiten); ohne gültige Sitzung 401
    ohne Cookie-Änderung (Review Focus 3).
11. **Entsperren lehnt Konten ohne Kennwort ab** und prüft die Karte über `checkCardAt` mit „dieselbe Person“ als
    Annahmeregel; Kennwortwechsel fällig → nur über die Anmeldeseite.
12. **Zwischenspeicher** der Folien je (Profil, innen/außen) 60 s, geleert bei jeder Folienänderung; `last_seen_at`
    der Geräte höchstens alle 10 min, nie am Spiegel.
13. **Geräte verwalten** (Profil ändern, entfernen) auf der Gestaltungskarte mit `system.ui_defaults` überall;
    `screensaver.assign` gilt nur für das Zuordnen des eigenen Browsers.
14. **Verlauf** mit `ref_type` `screensaver`, `screensaver_profile`, `screensaver_device`, `terminal_slide`.
15. **Live-Verbindungen:** Die Chat-Seitenleiste baut ihren Strom nach dem Entsperren selbst neu auf; andere Seiten
    mit eigenem Strom (Chat-Seite, MQTT-Broker, Verbindungs-Explorer) erst nach Neuladen – Hinweis in der Statusleiste.
16. **Kontowechsel** wird über den Kanal gemeldet (Anmeldeseite sendet `ende`), zusätzlich lehnt der Server das
    Entsperren ab, sobald eine gültige Sitzung besteht.
17. **`/schoner` hat kein `BaseData.Page`** und keinen Eintrag im Seitenaufbau-Register (eigener Kopf wie
    `login.gohtml`); die Seite `saver-device` ist Vorlage „Einstellungen“.
18. **Schnittstellen für Weg 2** bleiben offen: `slideViewer` und `saverProfile.SystemUserID` sind so gebaut, dass
    ein gekoppelter PC später mit dem Systembenutzer seines Profils rechnet; `saverPassFrom` und `saverProfileFor`
    hängen nicht am Browser-Rahmen.

## Vom Anwender entschieden (05.12.2026)

- Festlegung 5: Die Vorgabe „Allgemein“ hat immer keine Abteilung; nicht zugeordnete Geräte zeigen nur Folien ohne
  Daten.
- Festlegung 8: Speichert jemand ohne Freigabe-Recht eine Folie, fällt die Freigabe weg.
- Bauweise: mit Subagenten (superpowers:subagent-driven-development), Aufgabe für Aufgabe.

## Selbstprüfung

- **Abdeckung des Entwurfs (Paket 1):** Betrachter (A3), Player (A10), `pdh-saver.js` und `pdhSaverDirty` (A12),
  Profile und Zuordnung (A2, A9), Ausweis (A6), Start/Entsperren (A7, A8), Freigabe (A4), Gestaltungskarte und
  Rechte (A1, A5), Wach halten (A11), Handbuch (A4, A5, A9, A12, A13). Tests aus Entwurf 12.1: Token zurückgezogen
  (A7), Ausweis nie Sitzung (A6), kein Cookie auf `slides.json` (A7), nur freigegebene Folien und
  Abteilungsgrenze (A3), Vorgabe ohne Daten (A3), Zuordnen nur innen und mit Recht (A9), Entsperren dieselbe Person
  und Sperrfrist (A8), Terminal-Player unverändert (A3, A10). Weg 2 und 3 nicht enthalten.
- **Namen und Typen:** `saverProfile`, `saverViewPerms`, `slideViewer`, `saverPass`, `saverSettings`, `saverBoot`,
  `permSaverRelease`, `permSaverAssign`, `saverPublicPath`, `saverProfileFor` in allen Aufgaben gleich; Signatur
  `saverDecide(answers, waitedMs, expected)` in Aufgabe 12 einheitlich.
- **Proportion:** 13 Aufgaben; Testcode nur für Regeln mit Sicherheits- oder Datenfolgen, Oberfläche über Render-
  und Node-Tests sowie die Browserprüfung.
