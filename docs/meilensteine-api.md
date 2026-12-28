# Schnittstelle: Meilensteine der Projekte (ab Server 0.82.475)

Für Betreiber von Fremdprogrammen. Quelle im Server: `internal/web/milestones_api.go`.

## 1. Grundlagen

- Basis `/api/v1`, Anmeldung wie bei allen Wegen dort: `Authorization: Bearer <Token>` (`POST /api/v1/users/login`).
- Inhalt und Antwort sind JSON: `{"success": true, "data": …}` bzw. `{"success": false, "error": "Text"}`.
- Daten sind Text `JJJJ-MM-TT`, leer = nicht gesetzt. Unbekannte Felder werden abgelehnt (400).
- Es gelten dieselben Rechte und dieselbe Abteilungsgrenze wie auf der Projektseite, auch die Abteilung der Rolle und
  die Stammabteilung eines Administrators.

| Weg | Wirkung | Recht |
|---|---|---|
| `GET /projects/{id}/milestones` | Liste in der Reihenfolge der Seite | Sicht auf das Projekt |
| `POST /projects/{id}/milestones` | anlegen (am Ende der Liste) | `projects.edit` am Projekt |
| `GET /milestones/{id}` | einer, mit den sichtbaren verknüpften Aufgaben | Sicht auf das Projekt |
| `PUT /milestones/{id}` | genannte Felder ändern | `projects.edit` am Projekt |
| `POST /milestones/{id}/reach` | erreicht | `projects.edit` oder verantwortliche Person |
| `POST /milestones/{id}/status` | offen, in Gefahr, entfällt, Prognose | wie `reach`; `dropped` und Zurückholen nur `projects.edit` |
| `POST /milestones/{id}/tasks` | verknüpfte Aufgaben und Automatik | `projects.edit` am Projekt |
| `DELETE /milestones/{id}?stand=…` | endgültig löschen | `projects.admin` am Projekt |

## 2. Ein Meilenstein in der Antwort

```json
{
  "id": "0199…", "project_id": "0199…", "project_name": "Halle 3",
  "name": "Rohbau fertig", "description": "", "phase": "Bau",
  "planned_date": "2027-03-05", "forecast_date": "2027-03-10", "reached_date": "",
  "effective_date": "2027-03-10", "delta_days": 5, "state": "at_risk",
  "baseline_date": "", "shift_reason": "",
  "responsible_id": "0199…", "responsible_name": "Anna Beispiel",
  "auto_from_tasks": false, "tasks_total": 2, "tasks_done": 1,
  "tasks": [{"id": "0199…", "title": "Statik prüfen", "done": true}],
  "stand": "5f2c…", "url": "/projects/0199…?tab=milestones"
}
```

- `state`: `open`, `at_risk` (in Gefahr), `missed` (verpasst), `reached` (erreicht), `dropped` (entfällt). `missed` rechnet
  der Server aus dem Termin, es lässt sich nicht setzen.
- `effective_date`: Prognose, sonst geplanter Termin. `delta_days`: Abweichung vom geplanten Termin in Tagen.
- `baseline_date`: in einem freigegebenen Projektprotokoll festgesetzter Termin.
- `tasks` steht nur beim einzelnen Meilenstein. Aufgaben, die die Person nicht sehen darf, fehlen und zählen nicht mit.

## 3. Anlegen

```json
{"request_id": "erp-4711", "name": "Rohbau fertig", "planned_date": "2027-03-05",
 "description": "", "phase": "Bau", "forecast_date": "", "responsible_id": "", "confirm_due": false}
```

Pflicht sind `request_id` (höchstens 120 Zeichen, je Person eindeutig), `name` und `planned_date`. Neu angelegt antwortet
`201`. Kommt derselbe Auftrag noch einmal an, antwortet der Server `200` mit dem vorhandenen Meilenstein in seinem
heutigen Stand. Dieselbe `request_id` mit anderem Inhalt: `409`. Ist der Meilenstein inzwischen gelöscht, legt derselbe
Auftrag ihn neu an.

## 4. Ändern

**Jede Änderung nennt `stand` aus der letzten Antwort.** Hat ihn inzwischen jemand geändert, kommt `409`: neu lesen,
prüfen, noch einmal senden. Ein wiederholter Aufruf wirkt deshalb nie doppelt. Die Antwort enthält den neuen `stand`.

- `PUT /milestones/{id}`: `name`, `description`, `phase`, `planned_date`, `forecast_date`, `responsible_id`, `reason`,
  `confirm_due`. Fehlende Felder bleiben, `null` leert.
- `POST …/reach`: `reached_date` (ohne Angabe heute, nie in der Zukunft).
- `POST …/status`: `status` (`open`, `at_risk`, `dropped`) und/oder `forecast_date`, dazu `reason`, `confirm_due`. `open`
  öffnet auch einen erreichten oder entfallenen Meilenstein wieder.
- `POST …/tasks`: `task_ids` (Pflicht; ersetzt die sichtbaren Verknüpfungen, `[]` löst sie alle) und wahlweise
  `auto_from_tasks`. Verknüpfungen zu Aufgaben, die die Person nicht sehen darf, bleiben.
- Ist `baseline_date` gesetzt, braucht jede Verschiebung einen Grund (`reason`).
- Mit Automatik und verknüpften Aufgaben setzt der Server „erreicht“ selbst; `reach` antwortet dann `409`.

## 5. Freier Tag

Fällt ein neu gesetzter Termin auf einen freien Tag (Wochenende, Feiertag, Abwesenheit der verantwortlichen Person),
antwortet der Server `409` mit einem Vorschlag und ändert nichts:

```json
{"success": false, "error": "…", "free_day": {"message": "…", "day": "2027-03-06", "suggest": "2027-03-05"}}
```

Dann entweder den Vorschlag als Datum senden oder denselben Aufruf mit `"confirm_due": true` wiederholen.

## 6. Fehler

| Code | Bedeutung |
|---|---|
| 400 | Angabe fehlt oder ist ungültig (auch Nullzeichen im Text) |
| 401 | nicht angemeldet |
| 403 | Recht fehlt; unter `/projects/{id}/milestones` auch: Projekt einer anderen Abteilung oder ohne Ansichtsrecht. Administrator mit Stammabteilung: auf allen Wegen, wenn das Projekt außerhalb liegt |
| 404 | gibt es nicht; unter `/milestones/{id}` auch: für die Person nicht sichtbar |
| 409 | `stand` überholt, `request_id` schon anders verwendet, freier Tag (`free_day`) oder im jetzigen Zustand nicht möglich |
| 503 | Spiegelserver oder Wartung: später am aktiven Server wiederholen |
