# Schnittstelle: Startbildschirm, Werkzeuge und Anlegen in der PDH-App (ab Server 0.82.545)

Für die App-Entwicklung. Quelle im Server: `internal/web/app_cockpit.go`, `app_create.go`, `storage_keeper.go`.
Anmeldung und Signatur wie bei allen App-Wegen (`docs/app-formulare-api.md`, Abschnitt 1); schreibende Wege mit `X-PDH-Once`.

## 1. Was der Server kann

`GET /api/app/v1/me`: `features.cockpit` = true (fehlt es, zeigt die App Kacheln ohne Zahlen), `areas.tooling` = Werkzeuge
ansehen, `create` = `{"tooling", "equipment", "parts"}`: darf neu anlegen. Die Rechte sind die vom PC:

| Bereich | ansehen | neu anlegen |
| --- | --- | --- |
| Werkzeuge | `tooling.view` | `tooling.edit` |
| Betriebsmittel | `equipment.view` mit `infrastructure.view` | `infrastructure.edit` am übergeordneten Element |
| Material | Lager-Recht zum Ansehen | `inventory.create` am Lagerort; Menge mitbuchen: Recht für Zugänge |

## 2. Startbildschirm

- `GET /api/app/v1/cockpit`: `tiles` in der gewählten Reihenfolge: `key`, `label`, `value`, `sub`, `alert`, `failed` (Zahl
  nicht ladbar, Kachel bleibt ein Knopf). Schlüssel: `fault`, `task`, `maintenance`,
  `assign` (ab 0.82.546), `mine`, `tooling`, `equipment`, `stock`, `time`, `ticket`, `forms`, `shifts`, `chat`, `library`. Unbekannte auslassen.
  Ab 0.82.546 dazu `new_faults`: noch nicht begonnene Störungen der letzten 24 Stunden, neueste zuerst, ohne eigene Meldungen:
  `id`, `title`, `priority`, `asset`, `created_at`. Was die Person schon gesehen hat, merkt sich die App.
- `GET /api/app/v1/work/open?type=fault|ticket|task|maintenance`: alle sichtbaren offenen Vorgänge der Art, wie die Kachel
  zählt. `items` wie in `GET /work`, höchstens 100; `total` zählt alle.
- Gestaltet wird im PDH unter `/app/cockpit`: je Person, sonst Vorgabe für alle, sonst ab Werk. Team-Geräte: Vorgabe für alle.

## 3. Werkzeuge

- `GET /tooling`: `items` mit `id`, `number`, `engraved`, `name`, `kind`, `state`, `state_label`, `tone` (`green`, `blue`, `amber`, `red`, `gray`), `where`; `truncated`.
- `GET /tooling/{id}`: dazu `fields`, `field_sets`, `files` (laden über `GET /files/{id}`).
- `POST /scan` antwortet bei einem Werkzeug weiter mit `kind: "web"` und zusätzlich `tooling` (Kennung), wenn die Person es sehen darf.

## 4. Anlegen

- `GET /new/{area}` (`tooling`, `equipment`, `parts`): Auswahlen. `manufacturers`; Werkzeuge `kinds`, `places`; Betriebsmittel
  `types`, `root` (auch ganz oben erlaubt); Material `units`, `categories`, `places`, `book` (Menge mitbuchen). `places` ist ein
  Baum: `id`, `parent`, `name`, `path`, `type_label`, `off` (nur zum Aufklappen). Das übergeordnete Element eines
  Betriebsmittels kommt aus `GET /infra`: wählbar mit `add`.
- `POST /new/{area}`: `name` (Pflicht), `place` (Pflicht bei Werkzeug und Material), `kind` (Pflicht bei Werkzeug und
  Betriebsmittel), `number`, `parent`, `manufacturer`, `model`, `serial`, `notes`, `ean`, `category`, `unit`, `qty`, `blunt`.
  Antwort `id`, `number`, `note` (Hinweis, zum Beispiel Menge nicht gebucht). 422 mit `error` = nichts angelegt. Eine
  Wiederholung mit derselben `X-PDH-Once` liefert dieselbe `id`.
- `POST /new/{area}/{id}/photo`: Körper ist das Bild (JPEG, PNG, GIF oder WebP), höchstens 12 MB.

Bei Werkzeug und Material bekommt die verantwortliche Person des Lagerorts (`storage_nodes.keeper_id`, geerbt) eine Nachricht,
sonst die Bereichsadministratoren, sonst die Administratoren.

## 5. Offene Zuweisungen (ab 0.82.546)

Quelle: `internal/web/app_assign.go`. Darf verteilen: Broker ihre Arten (Benutzerstamm), Administratoren alle. Am Team-Gerät niemand.

- `GET /assign`: `items` mit `type`, `id`, `title`, `priority`, `priority_label`, `asset`, `age`, `creator` (höchstens 100 je Art), `total`, `me`,
  `people` (`id`, `name`, `other` = nicht Instandhaltung), `groups` (`id`, `name`). 403 ohne Recht.
- `POST /assign/{type}/{id}`: `{"target": "me" | "u:<id>" | "g:<id>"}`, Antwort `label` (wem; leer bei einer Wiederholung). 409 `app_conflict` =
  inzwischen vergeben, 422 = Ablehnung mit `error`.

## 6. Dasselbe im Browser (ab 0.82.546)

`internal/web/cockpit_start.go`: `/cockpit` zeigt dieselben Kacheln im PDH, `/cockpit/kacheln` liefert sie als HTML. An Handy und Tablet steht das Cockpit
auf der Startseite über den Widgets. `GET /branding` nennt dazu
`background` (Pfad oder leer), `background_cover` (Deckkraft der Grundfarbe darüber in Prozent) und `background_fit` (`cover`, `contain`). Wer hier eine Kachel ergänzt, ergänzt auch `startTileURL`.

## 7. Startbild (ab 0.82.552)

`internal/web/start_image.go`, Einstellung unter Server-Einstellungen → Erscheinungsbild → „Startbild der App“. `GET /branding` nennt `start_image`
(Pfad oder leer; ohne eigenes Bild das Hintergrundbild), `start_fit` (`cover`, `contain`), `start_transparency` (0 bis 100 Prozent) und die Zeiten
`start_in`, `start_hold`, `start_out` in Millisekunden (höchstens 2000, 3000, 2000). Alle Werte sind Text und zählen in `rev` mit. Für die Web-App
stehen dieselben Werte schon in `index.html`, siehe [web-app-api.md](web-app-api.md).
