# Meilensteine Paket 3, Rest: Schnittstelle und KI-Zugang – Plan

Grundlage: `specs/2026-12-16-projekt-meilensteine-design.md` (Abschnitte 4 und 7). Vorläufig 0.82.475, Migration 543.

## Umfang
- **Schnittstelle** `/api/v1/projects/{id}/milestones` (GET, POST) und `/api/v1/milestones/{id}` (GET, PUT, DELETE), dazu
  `…/reach`, `…/tasks` und `…/status` (offen, in Gefahr, entfällt, Prognose – wie die Tasten der Oberfläche).
- **KI-Zugang:** ein lesendes Werkzeug `milestones`. Der bestätigte Entwurf sagt ausdrücklich „schreibend nicht“; ein
  schreibendes Werkzeug wäre eine Entscheidung des Anwenders.

## Schritte
1. Schreibwege der Oberfläche (`milestones.go`, `project_plan.go`) in gemeinsame Funktionen ziehen; Verhalten der Seite bleibt.
   Vorhandene Integrationstests halten es fest.
2. Migration 543: `request_id` und Fingerabdruck am Meilenstein (Anlegen nie doppelt).
3. Schnittstelle (`milestones_api.go`) mit „stand“, Rechten (`gateRules`, Abteilung über das Projekt), Rückfrage „freier Tag“.
4. Werkzeug `milestones` (`mcp_milestones.go`).
5. Handbuch, Änderungsprotokoll, Übersetzungen, Beschreibung `docs/meilensteine-api.md`.

## Regeln
- Sicht: `canViewRec("project")`; unbekannt und nicht sichtbar lauten an `/milestones/{id}` gleich (404).
- Ändern `projects.edit`, Löschen `projects.admin`, Status und Prognose auch die verantwortliche Person – wie auf der Seite.
- „stand“ ist bei jedem Ändern Pflicht und wird unter der Zeilensperre geprüft; ein wiederholter Aufruf schreibt damit nie doppelt.
