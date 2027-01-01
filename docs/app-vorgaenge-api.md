# Schnittstelle: Zuständige an Vorgängen in der PDH-App (ab Server 0.82.482)

Für die App-Entwicklung. Quelle im Server: `internal/web/app_work.go`, `app_work_actions.go`, `app_work_merge.go`.
Alles hier kommt **zusätzlich**: Bestehende Felder und Wege sind unverändert, ältere Apps laufen weiter.

## 1. Grundlagen

- Basis: `/api/app/v1/work`. Anmeldung und Signatur wie bei allen App-Wegen (siehe `docs/app-formulare-api.md`, Abschnitt 1).
- Vorgangsarten (`{type}`): `fault`, `ticket`, `task`, `maintenance`.
- Jeder schreibende Aufruf braucht `X-PDH-Once` (UUID). Eine Wiederholung mit derselben Once ändert nichts.
- Ein Server vor 0.82.482 liefert `assignees`, `can.join` und `can.leave` nicht und kennt die beiden Wege nicht (404 ohne `code`).
  Fehlen die Felder, die Knöpfe ausblenden.

## 2. Zuständige lesen

`GET /api/app/v1/work` (Liste), die Vorgänge einer Anlage nach einem Scan und `GET /api/app/v1/work/{type}/{id}`
(Einzelansicht) enthalten:

```json
"assignees": [{"id": "0199…", "name": "Anna Beispiel"}, {"id": "0199…", "name": "Bernd Beispiel"}]
```

- Die erste Person ist hauptzuständig. Niemand zuständig: `[]`. Höchstens zehn Personen.
- Fehlt das Feld ausnahmsweise (Lesefehler am Server), den Vorgang ohne Zuständige anzeigen.
- „Meine Vorgänge“ enthält jeden Vorgang, an dem die Person zuständig ist, nicht nur als Hauptperson.
- Kurze Anzeige wie am PC: „Anna Beispiel +1“.

## 2a. Überfällig (ab Server 0.82.543)

Dieselben drei Antworten tragen je Vorgang

```json
"late": true
```

- `late` sagt, ob der Vorgang überfällig ist. Der Server rechnet nach seinem Ortstag; die App rechnet nicht selbst aus `due`.
- Wartende Vorgänge (`status` = `pending`) sind nicht überfällig. **Ausnahme:** eine unterbrochene Wartung, deren Termin vorbei ist –
  ohne Wiedervorlage sofort, mit Wiedervorlage ab dem Tag danach. Dann ist `late` wahr, obwohl `status` auf `pending` steht.
- Alle anderen Felder sind unverändert, auch `due` und `wait_until`. Fehlt `late` (älterer Server), zeigt die App Überfälliges wie bisher.

## 3. Sich dazunehmen und herausnehmen

| Aufruf | Wirkung |
|---|---|
| `POST /api/app/v1/work/{type}/{id}/join` | Die angemeldete Person wird zusätzlich zuständig. Alle bisherigen bleiben, die Hauptperson auch. Gibt es noch niemanden, wird sie hauptzuständig. |
| `POST /api/app/v1/work/{type}/{id}/leave` | Die angemeldete Person ist nicht mehr zuständig. War sie hauptzuständig, rückt die nächste nach. |

- Der Körper bleibt leer. Ein mitgeschicktes `base` stört nicht, es spielt hier keine Rolle.
- Es geht immer nur um die angemeldete Person. Andere Personen einzutragen ist in der App nicht vorgesehen.
- Der Status ändert sich nicht. Zum Beginnen bleibt es bei `…/start`: Das übernimmt nur einen **freien** Vorgang; ist er schon
  vergeben, trägt `start` niemanden ein.
- Ob es geht, steht in der Einzelansicht unter `can.join` und `can.leave`. Nötig ist dasselbe Recht wie für `can.start`:
  Bearbeiten-Recht in der Abteilung des Vorgangs oder beteiligt; Betrachter nie.
- Ist die Person schon zuständig (`join`) oder nicht zuständig (`leave`), passiert nichts, die Antwort ist trotzdem 200.

Antwort: die aktuelle Einzelansicht wie bei allen schreibenden Wegen. **Ausnahme:** Darf die Person den Vorgang nach `leave`
nicht mehr sehen, kommt nur

```json
{"type": "maintenance", "id": "0199…", "left": true}
```

Die App nimmt den Vorgang dann aus ihrer Liste.

| Fehler | Bedeutung |
|---|---|
| `403 app_no_permission` | Kein Recht am Vorgang |
| `404 app_not_found` | Vorgang gibt es nicht |
| `409 app_conflict` | Der Vorgang ist abgeschlossen oder archiviert oder wurde beim Speichern gerade geändert (Meldung anzeigen, neu laden); gilt auch für `…/start` |
| `422 app_invalid_input` | Mit Meldung zum Anzeigen, z. B. zehn Personen erreicht oder „Anlage im Bau“ und die Person ist nicht im Projekt |
| `503 app_unavailable` | Vorübergehend, später mit derselben Once erneut senden |
