# Schnittstelle: Nachschlagen in der PDH-App (ab Server 0.82.493)

Für die App-Entwicklung. Quelle im Server: `internal/web/app_library.go`. Alles hier ist nur lesend.

## 1. Grundlagen

- Anmeldung und Signatur wie bei allen App-Wegen (siehe `docs/app-formulare-api.md`, Abschnitt 1).
- Welche Bereiche die Person sieht, steht in `GET /api/app/v1/me` unter `areas`:
  `{"infra": true, "equipment": true, "knowledge": false, "parts": true}`. Fehlt `areas`, ist der Server älter und
  kennt die Wege nicht: Bereich ausblenden.
- Rechte wie im Browser. Ohne Recht für den Bereich: 403 `app_no_permission`. Fremdes, Gesperrtes und Unbekanntes
  antworten gleich: 404 `app_not_found`.
- Dateien an Störung, Ticket, Aufgabe und Wartung gibt es nur, wenn die Art in `allowed_types` des Geräts steht.

## 2. Wege

| Weg | Inhalt |
| --- | --- |
| `GET /api/app/v1/infra` | `items`: `id`, `parent` (nächste sichtbare Anlage darüber, sonst `""`), `name`, `type`, `type_label`, optional `equipment`, `construction`; Reihenfolge wie im Baum. `truncated`: es gibt mehr |
| `GET /api/app/v1/infra/{id}` | `name`, `path`, `type_label`, `fields` (`label`, `value`), `field_sets` (`name`, `fields`), `records` (Prüfungen & Nachweise: `kind`, `kind_label`, `title`, `next_due`, `last_done`, `state`, `files`) |
| `GET /api/app/v1/infra/{id}/documents` | `kinds`: `key`, `label`, `total`, `files`, `more`. Anlage samt Unteranlagen, je Art die neuesten 200. Parameter: `kind`, `q`, `from`, `to`, `order=old`, `after` (Wert aus `more`) |
| `GET /api/app/v1/knowledge` | `items`: `id`, `no`, `title`, `type`, `type_label`, `system`, `version`, `released`, `read_pending` |
| `GET /api/app/v1/knowledge/{id}` | dazu `content` (Text der gültigen Fassung in der Auszeichnung des PDH, `msMarkdown` in `ms.go`), `norm_refs`, `owner`, `files`, `related` |
| `GET /api/app/v1/parts` | `items`: `id`, `number`, `name`, `category`, `manufacturer`, `stock`, `unit`, `state`, `state_label`; höchstens 200, sonst `truncated`. Parameter: `q`, `status` (`low`, `critical`, `empty`), `cat` |
| `GET /api/app/v1/parts/{id}` | `number`, `name`, `unit`, `stock`, `reserved`, `state`, `state_label`, `fields`, `field_sets`, `places` (`path`, `qty`, `reserved`), `suppliers` (`name`, `number`, `phone`, `preferred`; ohne Preise), `files` |
| `GET /api/app/v1/files/{id}` | die Datei selbst, mit `Range`; `Cache-Control: private, no-store` |

Eine Datei in den Listen: `id`, `name`, `size` (lesbar, „1,2 MB“), `date`, je nach Liste `caption`, `origin` (Vorgang)
und `asset` (Unteranlage, an der sie liegt).
