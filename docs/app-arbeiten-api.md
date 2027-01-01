# Schnittstelle: Ersatzteile, Abschluss-Assistent, Zeiten, Schichtplan und Chat in der PDH-App (ab Server 0.82.494)

Für die App-Entwicklung. Quellen im Server: `internal/web/app_stock.go`, `app_complete.go`, `app_time.go`, `app_shifts.go`,
`app_chat.go`, `app_relay.go`. Geprüft und geschrieben wird mit denselben Funktionen wie in der Weboberfläche.

## 1. Grundlagen

- Anmeldung, Signatur und Fehlerform wie bei allen App-Wegen (siehe `docs/app-formulare-api.md`, Abschnitt 1).
- `GET /api/app/v1/me` nennt, was die Person darf:
  - `stock`: `{"view", "arts": [{"key","label","hint","ref","correct"}], "reasons": [...]}`; `arts` leer: ansehen, nicht buchen.
  - `features`: `{"complete", "time", "shifts", "chat"}`.
  Fehlt ein Feld, ist der Server älter und kennt den Bereich nicht.
- Jeder schreibende Weg braucht `X-PDH-Once`. Bleibt die Antwort aus oder kommt 503, dieselbe Anfrage mit derselben Kennung
  wiederholen: Geschrieben wird höchstens einmal. Bei 403, 404, 409, 422 und 423 ist nichts geschrieben.
  404 kommt auch, wenn der Vorgang oder das IT-Gerät inzwischen gelöscht ist: Meldung zeigen, die erfasste Zeit am Gerät behalten
  und ein anderes Ziel wählen lassen.

## 2. Ersatzteile

Suche und Einzelansicht stehen in `docs/app-nachschlagen-api.md` (`/parts`).

| Weg | Inhalt |
| --- | --- |
| `GET /stock/places` | `items`: `id`, `parent`, `name`, `type`, `type_label`, `parts` (verschiedene Teile an diesem Ort und darunter); `none`: Teile ohne Lagerort |
| `GET /stock/places/{id}` | `path`, `below` (Orte direkt darunter, wie oben), `items` (Teile genau hier): `id`, `number`, `name`, `unit`, `qty`, `stock`, `state`, `state_label`; `{id}` = `ohne`: ohne Lagerort |
| `GET /stock/targets?art=` | Orte, an denen die Person mit dieser Buchungsart buchen darf: `id`, `path` |
| `GET /stock/parts?art=&q=` | Teile zum Buchen: `id`, `number`, `name`, `unit`, `locs` (`id`, `path`, `qty`), `loc` (Ort vom Etikett). Statt `q`: `code` (Scan) oder `id` |
| `GET /stock/refs?q=&art=` | Vorgänge als Bezug: `ref`, `label`, `sub` |
| `POST /stock/bookings` | `art`, `ref` oder `infra`, `reference`, `notes`, `reason` (Korrektur), `items`: `part`, `place`, `qty` (Text, Komma erlaubt). Ganz oder gar nicht; Antwort `message` |

## 3. Abschluss-Assistent

| Weg | Inhalt |
| --- | --- |
| `GET /work/{type}/{id}/complete` | Angaben wie `GET /complete/…` im Web, ohne Checkliste und Adressen, dazu `parts` (vorgemerktes Material). Bei der Aufgabe eines Schärfauftrags auch `tooling` (offene Werkzeuge) |
| `POST /work/{type}/{id}/complete` | Felder wie `completionRequest` (`completion.go`), ohne `target`. Antwort: `closed`, `message`, `status`, `check`, `warning` (gespeichert, aber noch nicht abgeschlossen). Schärfauftrag: Ergebnisse je Werkzeug in `tooling`; fehlt das Feld, wird trotzdem abgeschlossen und der Auftrag steht unter „Ergebnis fehlt“ |
| `GET /work/{type}/{id}/material?q=` | Teile und Lagerorte, aus denen für diesen Vorgang genommen werden darf (auch `code=`) |
| `POST /work/{type}/{id}/material` | `part`, `place`, `qty`: reserviert sofort. Antwort `parts` |
| `POST /work/{type}/{id}/material/{item}/remove` | Reservierung zurück ins Lager. Antwort `parts` |

Liegt die Wiedervorlage beim Warten auf einem freien Tag, kommt 409 mit `code: "app_free_day"` und
`free_day: {"message","day","suggest"}`. Dann mit `due: "keep"` oder `due: "use=JJJJ-MM-TT"` und neuer Kennung erneut senden.

Arbeitet an einer Wartung noch jemand anderes, kommt beim Abschließen 409 mit `code: "app_conflict"` und
`others_open: ["Eva Muster (Station 2)"]`. Nachfragen und mit `close_others: true` und neuer Kennung erneut senden: Der Abschnitt
der anderen Person endet ohne Buchung, ihre Zeit kommt als Vorschlag in die Zeiterfassung.

Der ältere Kurzweg `POST /work/{type}/{id}/finish` verhält sich ab Server 0.82.538 genauso: 409 `app_conflict` mit `others_open`,
und nichts ist gespeichert, auch `text` nicht; bestätigen mit `close_others: true`. Ältere Apps kennen das Feld nicht und zeigen nur den Satz –
dann am PC oder mit der neuen App abschließen. `/finish` erfasst keine Zeit: Die Zeit des eigenen Abschnitts kommt als Vorschlag,
der Hinweis darauf steht in `hint`.

## 3a. Rundgang: Stationen, Unterbrechen, Weitermachen (ab Server 0.82.538)

Alles hier kommt zusätzlich. Ein älterer Server kennt `/pause` nicht (404 ohne `code`) und liefert die Felder nicht.

`GET /work/maintenance/{id}` enthält je Punkt in `steps` zusätzlich `station_id`, `station_name`, `checklist`, `sort`, `checked_by`,
`checked_at` (oder `null`) und `filled` (erfasst), dazu:

- `stations`: `[{"id","no","name","done","total"}]` in der Reihenfolge des Rundgangs; ohne Rundgang `[]`.
- `pause`: letzte Unterbrechung `{"by","at","station","station_no","station_count","note","note_by","auto"}` oder `null`. `auto`: nach zwei
  Stunden ohne Punkt von selbst unterbrochen; die Notiz davor bleibt stehen, `note_by` nennt dann, wer sie schrieb (fehlt, wenn `by`). `at` ist fertiger Text („10:42“, an anderen Tagen „31.12. 10:42“).
- `sessions_open`: wer außer der angemeldeten Person gerade daran arbeitet `[{"name","station_no"}]`. Lesen ändert nichts.

Der erste gespeicherte Punkt (`POST …/steps/{stepID}`, immer mit `version`) beginnt den Abschnitt der Person. Weitermachen heißt
einfach: den nächsten Punkt speichern – auch an einem anderen Gerät.

| Weg | Inhalt |
| --- | --- |
| `GET /work/maintenance/{id}/pause?opened=` | Vorbelegung: `suggest_start`, `suggest_min`, `stations`, `station_id`, `colleagues`. Steht `stops` da (`clock`, `work`), läuft schon eine Zeit an diesem Auftrag: Sie endet, `minutes` weglassen. `other`: Hinweis anzeigen |
| `POST /work/maintenance/{id}/pause` | `minutes` (1–1440), `start` (`JJJJ-MM-TTTHH:MM`, Ortszeit), `colleagues`, `note` (höchstens 500 Zeichen), `station_id`, `opened_at`. Antwort: `message`, `minutes`, `stopped`, `waiting` |

Gebucht wird mit `X-PDH-Once` genau einmal; `once` im Körper zählt nicht. Nur Wartungen mit Checkliste lassen sich unterbrechen
(sonst 422). Ist der Auftrag nicht mehr offen oder der eigene Abschnitt schon beendet, kommt 409 `app_conflict`.

`GET /scan?code=` einer Anlage enthält `rounds`: offene Rundgänge, die dort eine Station haben und nicht schon in `items` stehen –
`{"type","id","title","status","due","station_id","station_no","station_count","paused"}`. Nur Aufträge, die die Person öffnen darf.

## 4. Zeiten

| Weg | Inhalt |
| --- | --- |
| `GET /time/day?d=JJJJ-MM-TT` | wie `GET /time/day` im Web: `entries`, `free`, `busy`, `axis`, `activities`, `suggestions`, `dst` |
| `GET /time/refs?q=` | Vorgänge (`data`), ohne `q` die eigenen offenen; nur Arten, für die das Gerät freigegeben ist |
| `GET /time/it-assets?q=` | IT-Geräte (`data`); 403 ohne Recht |
| `POST /time/entries` | `start`, `end` (`JJJJ-MM-TTTHH:MM`, Ortszeit), `kind` (`ref`, `plant`, `it_asset`, `other`), `ref_type`, `id`, `note`, `activity`. Antwort `id`, `message` |
| `POST /time/entries/{id}/remove` | eigene Buchung zurücknehmen oder Vorschlag ablehnen |
| `POST /time/entries/{id}/confirm` | Vorschlag bestätigen |

Anlagen und Fahrzeuge wählt die App aus `GET /infra` (`fleet`: Fuhrpark).

## 5. Schichtplan

`GET /shifts?week=JJJJ-MM-TT&model=`: `week`, `prev`, `next`, `this`, `label`, `model`, `models`, `days`, `rows` (Schichten),
`duties` (Sonderdienste, Telefonnummer nur, wenn bei der Dienstart eingeschaltet), `away`. Je Tag eine Zelle mit `people`
(`name`, `me`, `external`, `away`, `phone`) und `under` (Mindestbesetzung unterschritten). Gründe von Abwesenheiten außer Urlaub
und Notizen zur Einteilung liefert der Weg nicht.

## 6. Chat

| Weg | Inhalt |
| --- | --- |
| `GET /chat` | `me`, `users` (ohne E-Mail), `teams`, `conversations` wie im Web |
| `GET /chat/unread` | `unread`, `mentions` |
| `GET /chat/{id}/messages?before=` | `messages`, `has_more`, `reads` |
| `POST /chat/{id}/messages` | `body`, `parent` (Antwort in einem Kanal). Antwort: die Nachricht |
| `POST /chat/{id}/files?name=` | eine Datei, Körper = Datei, höchstens 20 MB |
| `POST /chat/{id}/read` | alles gelesen |
| `POST /chat/direct` | `user`: Unterhaltung mit einer Person öffnen. Antwort `id` |
| `GET /chat/files/{id}` | Datei laden |

Einen Ereignisstrom gibt es für die App nicht; sie fragt nach, solange der Chat offen ist.
