# Zuständige Paket 2 – Wartung, Rüstzeiten, Projekte, IT-Geräte (0.82.478)

Entwurf: `docs/superpowers/specs/2026-12-16-zustaendige-design.md`. Paket 1 (Tickets, Störungen, Aufgaben) ist gebaut;
Paket 3 (Planer, Leitstand, App, Terminal) folgt. Stillstand und KVP bekommen keine Liste.

1. **Migration 544:** `record_assignees` auch für `maintenance_task`, `maintenance_plan`, `setup`, `project`, `it_asset`;
   beide Auslöser, Aufräumen beim Löschen, Übernahme von `assigned_to` (wiederholbar, ohne Hinweise), Sicht
   `project_people` mit allen Zuständigen (Mitglied ist nicht Zuständiger).
2. **`internal/core/assignees`:** neue Arten, Kurzname `maintenance`, Übernahme Plan → Auftrag.
3. **Wartung:** Plan mit Liste, neue und offene Aufträge folgen ihr (außer von Hand geändert), Anlegen mit Liste.
   Termine eines Plans und Fälligkeiten rechnen weiter mit der Hauptperson.
4. **Projekte, Rüstzeiten, IT-Geräte:** Anlegen und Ändern mit Liste, Schnittstelle liefert sie zusätzlich.
5. **Programmweit:** Sicht, „meine“, Hinweise, Verfügbarkeit im Projektmodus, Protokolle, Kalender, Umwandeln.
6. **Oberfläche:** Auswahl „Zuständig“ mit mehreren Personen nur im neuen Rahmen; der klassische ändert weiter nur die
   Hauptperson. Einzelwege (Planer, Terminal, Leitstand, Broker) wechseln die Hauptperson, die übrigen bleiben.
7. Wächter erweitert, Handbuch, Übersetzungen, Änderungsprotokoll.
