# Meilensteine in Projekten und der Projektplanung – Entwurf

Stand 16.12.2026, Entwurf zur Bestätigung durch den Anwender. Es wird noch nichts gebaut.
Grundlage: `origin/main` mit 0.82.198; höchste Migration 346 (`346_gesamtinventur`).

## 1 Ziel und Bestandsaufnahme

**Ziel:** Ein Projekt bekommt Meilensteine – wichtige Termine („Fundament fertig“, „Abnahme Anlage“) mit Status, Verantwortlichen und optionaler Bindung an Aufgaben. Sie erscheinen in der Projektseite, im Zeitstrahl der Projektplanung, in Erinnerungen, Widget, Strg+K und am Leitstand.

**Bestand (nur gelesen):**
- Tabelle `projects` (Migration 038): Name, Beschreibung, `start_date`, `end_date`, `status` (Planung/aktiv/pausiert/…), `responsible_to`, `infrastructure_id`, `cost_center_id`. Aufgaben hängen über `tasks.project_id` am Projekt.
- Seiten: `internal/web/projects_handler.go` (Liste, Detail), `projects_tree.go` (Baum im neuen Rahmen), `project_members*.go` (Mitgliederliste, Projektmodus/Anlagen im Bau), Vorlagen `web/templates/projects.gohtml`, `project_detail.gohtml`. Reiter heute: Übersicht, Feldsätze, Dokumente, Verknüpfungen, Historie.
- Zeitstrahl: nur das Dashboard-Gantt (`GanttItem` in `handler.go`, `buildDashboardGantt`, `scopeGantt`) für Aufgaben, Tickets, Wartung, Störungen – **kein Projekt-Gantt, keine Meilenstein-Raute**. Aufgaben haben `start_date`/`due_date`.
- Rechte: `projects.view` (eigenes Ansichtsrecht seit 0.82.3), `projects.edit`, `projects.admin` (endgültig löschen); je Datensatz `h.hasPermRec(r, "projects.edit", "project", id)`; Bau-Sperre über `constructionSees` und Mitgliederliste.
- Benachrichtigung: `h.systemNotify` (Beispiele in `kvp.go`: Rückmeldefrist, Maßnahme „bis …“); tägliche Läufe gibt es bei Prüfpflichten und Rechtsquellen.
- Strg+K: `palette.go` Liste der Arten (`{"project","projects","Projekt","/projects/"}`).
- Historie/Anhänge/Feldsätze hängen über `ref_type`; App-Schnittstelle `/api/app/v1` kennt noch keine Projekte.

**Einhängepunkte:** neuer Reiter in `project_detail.gohtml`, neue Tabelle, eigener Erinnerungslauf, eigene Zeitstrahl-Ansicht je Projekt (Wiederverwendung der Gantt-Darstellung des Dashboards), Palette-Eintrag, Widget-Register der Startseite.

## 2 Fachlich

Ein **Meilenstein** gehört zu genau einem Projekt und hat:
- Name (Pflicht), Beschreibung (frei), Reihenfolge (Zahl, per Ziehen änderbar), optionale **Phase/Gruppe** (Freitext je Projekt, z. B. „Planung“, „Bau“, „Abnahme“; Meilensteine einer Phase stehen zusammen).
- **Termine:** *geplant* (Pflicht, Datum), *prognostiziert* (frei, sonst = geplant), *erreicht* (Datum, gesetzt beim Erreichen). Die Abweichung prognostiziert − geplant wird als „+3 Tage“ angezeigt.
- **Status:** `open` (offen), `at_risk` (in Gefahr), `reached` (erreicht), `missed` (verpasst). *In Gefahr* setzt man von Hand oder es ergibt sich aus Prognose > geplant. *Verpasst* ergibt sich, wenn der geplante Termin überschritten und nichts erreicht ist (berechnet, kein Handgriff); man kann dennoch später „erreicht“ setzen (Datum bleibt als Verspätung sichtbar).
- **Verantwortliche Person** (aus dem Benutzerstamm; Vorgabe = Projektleitung).
- **Verknüpfte Aufgaben** (optional, n:m): Aufgaben desselben Projekts. Modus je Meilenstein: *automatisch* – erreicht, sobald alle verknüpften Aufgaben erledigt sind (Erreichtdatum = Erledigungsdatum der letzten); wird eine verknüpfte Aufgabe wieder geöffnet, fällt der Meilenstein auf offen zurück –, oder *von Hand*. Ohne verknüpfte Aufgaben ist nur Handbetrieb möglich.
- Kein Meilenstein ohne Projekt; keine Abhängigkeiten zwischen Meilensteinen in Paket 1–3 (Reihenfolge reicht).

## 3 Oberfläche

Beide Rahmen; Farben nur über Variablen/`tokens.css`, Fiori und Fluent, hell/dunkel; neue Regeln in `web/static/ui/`, Texte über `pdhT`.

- **Reiter „Meilensteine“** im Projekt (Zähler „3/5 erreicht“): Liste nach Phasen gruppiert, je Zeile Raute-Symbol in Statusfarbe, Name, geplant/prognostiziert, Abweichung, Verantwortliche, Fortschritt der verknüpften Aufgaben („4 von 6“). Unter der Zeile klappt die Kurzansicht auf (Beschreibung, Aufgabenliste, Historie), Funktionen im Menüband (Neu, Bearbeiten, Erreicht setzen, Aufgaben verknüpfen, Löschen – ohne Recht ausgegraut mit Grund). Im Baum-und-Detail-Aufbau des neuen Rahmens erscheinen Meilensteine als Blätter unter dem Projekt.
- **Karte auf der Übersicht** des Projekts: „Nächster Meilenstein“ und Zahl verpasster.
- **Zeitstrahl der Projektplanung** (Paket 2): neue Ansicht „Zeitplan“ am Projekt mit Aufgaben als Balken (aus `start_date`/`due_date`) und Meilensteinen als **Raute** am prognostizierten Termin, geplanter Termin als dünne Marke; heutige Linie; Farbe nach Status. Wiederverwendung der Darstellung des Dashboard-Gantts; Ziehen der Raute ändert den prognostizierten Termin (nur mit Recht).
- **Widget „Nächste Meilensteine“** (Startseite, Paket 3): nächste 10 offenen, über alle sichtbaren Projekte, verpasste rot; Klick führt zum Projekt.
- **Strg+K:** neue Art „Meilenstein“ (Treffer: „Name · Projekt“).
- **Leitstand/Infobildschirm:** neue Folienart „Meilensteine eines Projekts“ (Paket 3) und Raute im Zeitstrahl des Leitstands nur, wenn das Projekt freigegeben ist (Gäste sehen nur, was der Leitstand ohnehin zeigt, also Name und Termin, keine Personen).
- Handy: Liste untereinander, keine waagrechten Überläufe; Zeitstrahl horizontal scrollbar. Mindestens bei 320, 390, 768, 1024, 1366 px prüfen.

## 4 Rechte, Sicht, Historie

**Empfehlung: kein neues Recht, `projects.view/edit/admin` wiederverwenden.** Begründung: Meilensteine sind Teil des Projekts; wer das Projekt ändern darf, plant auch dessen Termine. Ein eigenes Recht hieße Migration, Rollenpflege und mehr Verwirrung ohne Nutzen.
- Ansehen: wer das Projekt sehen darf (`projects.view` mit Abteilung des Projekts, Mitglieder, Bau-Sperre über `constructionSees`) – eine Regel für alle Wege (Liste, Widget, Strg+K, App, MCP, Leitstand).
- Anlegen/Ändern/Erreicht setzen/Aufgaben verknüpfen: `projects.edit` am Projekt über `h.hasPermRec(r, "projects.edit", "project", id)` (Abteilungsebene) **oder** Projektleitung/Mitglied mit Bearbeitungsrecht im Projekt. Die verantwortliche Person eines Meilensteins darf diesen auf „erreicht/in Gefahr“ setzen und den prognostizierten Termin ändern, aber nicht löschen oder die Planung ändern (Vorschlag).
- Löschen: nur `projects.admin` (Bereichsadministrator) endgültig; sonst „Entfällt“ (archiviert, bleibt in der Historie sichtbar).
- Schreibende Wege unter `/api/v1` brauchen eine Regel in `gateRules` (`perm_gate.go`), sonst 404; Schreibwächter für Spiegel/Wartung wie bei Projekten.
- Zuweisen von Aufgaben nur, wenn die Aufgabe im selben Projekt liegt und die Person sie sehen darf.
- Historie: Änderungen (Termine, Status, Verantwortliche, Verknüpfungen, automatisches Erreichen mit Grund) in der Projekt-Historie mit Namen (`ref_type='milestone'`, in der Historie des Projekts mit eingeblendet); nirgends ohne Ansichtsrecht des Projekts.
- **Alles Buchbare im Stamm:** Meilensteine sind keine Buchungen, die Regel greift nicht; die Zeit-/Materialbuchungen am Projekt bleiben unverändert.
- Projektmodus: Meilensteine eines Projekts, das eine Anlage im Bau trägt, sind für Nicht-Mitglieder unsichtbar (wie die Aufgaben des Projekts).

## 5 Erinnerungen

Täglicher Lauf (nicht am Spiegel, nicht in der Wartung), nach dem Muster der Prüfpflichten:
- X Tage vor dem prognostizierten Termin (Vorgabe 7, je Projekt änderbar; 0 = aus): Nachricht an die verantwortliche Person über `systemNotify` mit Link `/projects/{id}?tab=milestones`.
- Am Tag nach Überschreitung ohne Erreichen: „Meilenstein verpasst“ an Verantwortliche und Projektleitung, einmalig; danach wöchentlich, bis erreicht oder neu terminiert.
- „In Gefahr“-Wechsel und automatisches Erreichen: Hinweis an Projektleitung.
- Merken je Meilenstein, was schon gemeldet wurde (`last_notified_*`), damit nichts doppelt kommt; Empfänger nur mit Sicht auf das Projekt (Bau-Sperre).

## 6 Datenmodell

Migration: **347 `347_project_milestones`** (nächste freie nach 346 auf `origin/main`; vor dem Bau erneut gegen `origin/main` prüfen und `migrations/checksums.txt` per `PDH_MIGRATIONS_APPEND=1` eintragen).

- `project_milestones`: `id UUID` (UUIDv7, `pdh_uuid_v7()`), `project_id UUID NOT NULL REFERENCES projects ON DELETE CASCADE`, `name`, `description`, `phase`, `sort_order int`, `planned_date date NOT NULL`, `forecast_date date`, `reached_date date`, `status` (CHECK open/at_risk/reached/missed/dropped), `auto_from_tasks bool`, `responsible_id UUID REFERENCES users`, `archived_at`, `created_by`, `created_at`, `updated_at`, Merkfelder `notified_due_at`, `notified_missed_at`.
- `project_milestone_tasks (milestone_id, task_id)` PK beide, beide `ON DELETE CASCADE`.
- Einstellung je Projekt: Spalte `projects.milestone_lead_days int DEFAULT 7`.
- Indizes: `(project_id, sort_order)`, `(forecast_date) WHERE reached_date IS NULL AND archived_at IS NULL`, `(responsible_id) WHERE reached_date IS NULL`, `project_milestone_tasks(task_id)`.
- „Verpasst“ wird berechnet (`planned/forecast < heute AND reached_date IS NULL`), nicht gespeichert; Status `missed` nur als Filter.
- Automatik: ein Eintrag in der Aufgaben-Speicherstelle (nach Statuswechsel einer Aufgabe, in derselben Transaktion) prüft alle Meilensteine mit `auto_from_tasks` dieser Aufgabe; eine Regel, ein Wächtertest (kein anderer Weg setzt `reached_date`).
- Löschen: Projekt löschen löscht Meilensteine (CASCADE, mit der Historie wie heute). Einzelner Meilenstein: Archivieren („Entfällt“), endgültig nur `projects.admin`.

## 7 Schnittstellen, Handbuch, Version

- REST `/api/v1/projects/{id}/milestones` (GET/POST), `/api/v1/milestones/{id}` (GET/PUT/DELETE), `…/reach`, `…/tasks`; Rechte-Regeln in `perm_gate.go` mit `hasPermRec`.
- App (`/api/app/v1`): Projekte gibt es dort noch nicht – **kein Teil dieses Entwurfs**; Meilensteine kommen mit einer App-Projektansicht, falls gewünscht.
- MCP: lesendes Werkzeug `milestones` (Liste je Projekt, offen/verpasst), über `mcpRegister` mit Sicht wie die Oberfläche; schreibend nicht.
- Handbuch: Kapitel „Aufgaben & Projekte“, Abschnitt „So planst du Meilensteine“ mit `.hb-howto`, Skizze (Raute im Zeitstrahl, `help_figures.gohtml`); Strg+K-Liste und Widget-Katalog.
- Änderungsprotokoll: `### Neu`, je Paket eine Korrekturversion (nächste nach dem Stand von `main` zum Bauzeitpunkt, heute 0.82.199, 0.82.200, 0.82.201 – vor dem Bau gegen `origin/main` prüfen); bei Rechten nichts unter `### Sicherheit`, da keine neuen.
- Übersetzungen der Oberflächentexte (en/ro/tr/mk) mitziehen.

## 8 Pakete

| Paket | Inhalt | Aufwand |
|---|---|---|
| 1 | Migration, Stamm, Liste, Reiter/Karte im Projekt (beide Rahmen), Rechte, Historie, Strg+K, Handbuch, Tests (Sicht, Bau-Sperre) | mittel (ca. 3–4 Tage) |
| 2 | Zeitplan mit Aufgabenbalken und Raute, Ziehen, Abhängigkeit von Aufgaben (Automatik, Aufgaben-Verknüpfung), Wächter | mittel–groß (ca. 4–5 Tage) |
| 3 | Erinnerungslauf, Widget „Nächste Meilensteine“, Leitstand-Folie, MCP-Werkzeug, REST-Feinschliff | klein–mittel (ca. 2–3 Tage) |

Jedes Paket: Browserprüfung in beiden Rahmen, Fiori/Fluent, hell/dunkel, 320–1366 px.

## 9 Offene Fragen an den Anwender

1. **Rechte:** Genügt `projects.edit` (Empfehlung: ja, kein neues Recht), oder soll es ein eigenes Recht „Meilensteine bearbeiten“ geben?
2. **Verantwortliche Person eines Meilensteins** darf Status und Prognose selbst setzen, auch ohne `projects.edit`? Empfehlung: ja.
3. **Automatik:** Meilenstein „erreicht“, sobald alle verknüpften Aufgaben erledigt sind; Wiederöffnen einer Aufgabe nimmt ihn zurück. Empfehlung: ja, einstellbar je Meilenstein (Standard: Handbetrieb, wenn keine Aufgabe verknüpft).
4. **Phasen:** Freitext je Projekt (Empfehlung) oder feste Liste?
5. **Erinnerung:** Vorlauf 7 Tage, danach wöchentlich bei Verspätung, Kanal nur PDH-Nachricht (E-Mail über die vorhandene Benachrichtigungseinstellung der Person). Passt das so?
6. **Leitstand und Gäste:** Folie nur für freigegebene Projekte mit Name und Termin, ohne Personen – oder gar keine Leitstand-Anzeige? Empfehlung: Folie ja (Paket 3), Zeitstrahl-Raute am Leitstand nein.
