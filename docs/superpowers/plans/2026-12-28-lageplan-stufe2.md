# Lageplan-Auswahl Stufe 2: Terminal und Kiosk – Bauplan

Entwurf: `specs/2026-12-27-lageplan-design.md`, Stufe 2 freigegeben 28.12.2026 („gleich bauen“).

## Wo am Terminal eine Anlage gewählt wird

| Stelle | heute | Stufe 2 |
|---|---|---|
| Assistent Störung, Ticket, Stillstand, Rüsten (samt Nachtragen) | Schritt „Wo?“ (Ebenen) | Lageplan zusätzlich |
| Assistent Zeiterfassung, Ziel „Anlage“ | Ebenen | Lageplan zusätzlich |
| Assistent Formular (Bezug Anlage, Feld Anlage) | Liste | Lageplan zusätzlich |
| Betriebsmittelausgabe im Kiosk-Stil (`/bm`, Schritt 3) | Auswahlliste | Knopf „Auf dem Lageplan wählen“ |
| Material buchen (`/inventory/book`) | gemeinsamer Auswahlbaustein | dieselbe Ansicht, für Finger |
| Vorgänge, Wartungen, HMI, Erfassen, Schichtplan | keine Anlagenwahl | unverändert |
| alte Formularseiten `/terminal/stoerung` … | Rückfallweg | unverändert |

## Festlegungen

- **Einstellung je Terminal** (Benutzerseite des Terminals): Lageplan „aus“, „zusätzlich, mit der Liste beginnen“
  (Vorgabe), „mit dem Lageplan beginnen“; dazu „Beginnen mit“: von selbst (Anlage des Terminals) oder ein bestimmter
  Plan. Migration 557, Spalten `site_plan_mode` und `site_plan_id` in `terminal_settings`.
- **Sicht:** Grundlage ist `terminalPlantTree` – genau der Baum, den der Assistent zeigt. Geliefert werden nur Pläne von
  Anlagen dieses Baums und nur Flächen darauf. Ein Plan **oberhalb** (Halle, Gelände) zeigt mehr als den eigenen
  Bereich; ihn gibt es nur, wenn ihn die Verwaltung für dieses Terminal ausdrücklich als Startplan wählt. Auch dann
  werden nur eigene Flächen genannt.
- **Auslieferung:** Plandaten stehen im Datenblock der Assistentenseite; Bilder unter `/terminal/lageplan/bild/{id}` nur mit
  Gerätesitzung oder Testansicht. `/lageplan/*` verlangt von einem Systembenutzer ebenfalls die Gerätesitzung und
  liefert ihm dieselbe Menge wie der Assistent.
- **Bedienung:** Bild eingepasst; Zoomen mit zwei Fingern, Rad oder +/−, Verschieben mit einem Finger. Tippen zählt nach
  Lage: Flächen unter 44 px bekommen einen unsichtbaren Rand bis 44 px. Trifft ein Tipp mehrere Flächen, fragt das
  Terminal „Welche?“. Eine Taste wechselt zur Liste und zurück; die Ebene bleibt.
- **Eine Zeichenlogik:** `pdh-siteplan.js` zeichnet Bild und Flächen für alle; neu darin die Fingerfläche
  (`pdhSitePlanTouch`). Stil dazu in `pdh-siteplan-touch.css` (Terminal lädt `pdh.css` nicht).

## Schritte

1. Migration 557, Einstellung lesen/speichern, Auswahl auf der Benutzerseite (Tests: Speichern, Rechte, Verlauf).
2. Server: Planmenge des Terminals, Bildweg, `/lageplan/*` für Systembenutzer (Tests: fremde Anlagen, Bau, Startplan
   oberhalb, ohne Gerätesitzung, ausgeschaltet).
3. `pdh-siteplan.js`: Treffer, „Welche?“, Zoom, Fingerfläche (Tests mit node).
4. Assistent: „Wo?“, Zeiterfassung, Formular (Tests mit der vorhandenen Attrappe).
5. Material buchen und Betriebsmittelausgabe.
6. Handbuch, Übersetzungen, CHANGELOG, VERSION, AGENTS, Entwurf; Browserprüfung mit Edge.
