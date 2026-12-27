# Bauplan: Schnittstelle domainctl ↔ PDH, Pakete 1–3 (0.82.463)

Entwurf: `docs/superpowers/specs/2026-12-27-domainctl-schnittstelle-design.md`. Paket 4 und 5 sind nicht Teil.

## Abweichungen vom Entwurf (jeweils der sicherere Weg)

- `users.email` ist seit Migration 281 kein Pflichtfeld mehr: eine Kopie ohne Mail bekommt `NULL`, kein Platzhalter.
- „Geschützt“ ist eine Positivliste: nur Rechte aus `rbac.directoryHarmless` sind unbedenklich, jedes andere (auch jedes
  künftige) schützt. Zusätzlich geschützt: Zusatzrolle, „Nur SSO“-Ausnahme (Notfall-Konto), „Administrator in Nextcloud“.
- Herkunft strenger als die Anmeldung: Loopback ohne Weiterleitungs-Kopfzeilen gilt als fremd (Tunnel/Proxy ohne
  Kopfzeilen nicht unterscheidbar); hinter dem eigenen Proxy genau ein `X-Forwarded-For`-Eintrag.
- Die Datenbank selbst verhindert, dass eine Kopie oder Schnittstellen-Sperre nebenbei aktiv wird (Auslöser).

## Dateien

| Datei | Inhalt |
|---|---|
| `migrations/533_directory_sync.up.sql` | Spalten `directory_copy`, `directory_lock`, `directory_nc_release`; `directory_links`; Auslöser; Bot „domainctl“; Recht `system.directory_sync`; `directory.server_id` |
| `internal/core/rbac/directory.go` | `DirectorySafe(perm string) bool` |
| `internal/web/directory_guard.go` | `directoryOriginOK(r, cfg authNetConfig) bool`, Schlüssel erzeugen/prüfen, Bremse, `DirectoryAPI() http.Handler` |
| `internal/web/directory_store.go` | `directoryUsers(ctx, q, id)`, `directoryRoles`, `directoryGroups`, Stand/ETag |
| `internal/web/directory_api.go` | GET `/stand`, POST `/benutzer`, PATCH `/benutzer/{id}`, PUT/DELETE `…/verknuepfung` |
| `internal/web/directory_admin.go` | Seite `/admin/domainctl`, Widget `stat_directory`, `/users/{id}/freischalten` |
| `internal/web/nextcloud_sync.go` | Kopien unberührt, einmalige Freigabe |
| `internal/web/mirror.go` | `/api/directory/` durchlassen (503 kommt aus der Schnittstelle) |
| `internal/web/testcopy.go` | Testkopie: Abgleich aus, Schlüssel weg |
| `scripts/import-nextcloud-pdh-users.sh` | Kopien und gesperrte Konten auslassen |

## Tests (zuerst rot)

- `internal/core/rbac/directory_test.go`: jedes Recht der Migrationen ist als unbedenklich oder geschützt eingeordnet;
  unbekannt = geschützt.
- `internal/web/directory_guard_test.go`: Tabelle Herkunft (Internet, Cloudflare, gefälschte Kopfzeilen, TCP-Tunnel,
  LAN über nginx, Tailscale, ohne HTTPS).
- `internal/web/nextcloud_sync_test.go`/`directory_nc_test.go`: Kopie – kein Sperren, keine Gruppenänderung; Freigabe einmal.
- `internal/web/directory_integration_test.go` (Tag `integration`): Nachweise 1–8 des Entwurfs.
