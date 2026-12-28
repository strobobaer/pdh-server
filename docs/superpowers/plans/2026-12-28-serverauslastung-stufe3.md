# Serverauslastung Stufe 3: Grafana-Dashboard (0.82.471)

Entwurf: `../specs/2026-12-26-serverauslastung-design.md`, „Widget und Grafana“.

1. Migration 539: Schema `stat_load` (Sichten `servers`, `minute`, `hour`, Funktion `series` wählt Minuten- oder
   Stundenwerte), Kachel „Serverauslastung“, Leserecht von `pdh_grafana` auf `server_load_*` entziehen.
2. Leserolle `pdh_stat_load` (nur `stat_load`), Kennwort aus `PDH_GRAFANA_DB_PASSWORD` abgeleitet – damit reicht
   das Kennwort einer anderen Datenquelle nicht. `grafanadb`, `install-grafana.sh`.
3. Durchreicher: Recht `system.load_view` für Dashboard und Datenquelle; Sperren auch für neue Abfrage-API
   und Alarme; Momentaufnahmen und öffentliche Dashboards nach ihrem Inhalt (`grafana_share.go`). Kachel, Widget und Wandbildschirm ebenso.
4. Datenquelle legt das PDH selbst in Grafana an (Muster der Abteilungs-Datenquellen): kein Grafana-Neustart,
   gilt nach Update und Rollentausch. Dashboard liegt im vorhandenen Ordner „PDH“ (wird selbst nachgeladen).
5. Handbuch, Änderungsprotokoll, AGENTS.md.

## Nach der Prüfung (28.12.2026)

- `grafanaGuard` entscheidet am Aufruf, `grafanaContentCheck` klärt mit Rückfragen bei Grafana: Momentaufnahmen (bekommen
  beim Anlegen die Kennzeichnung `pdhRechte`), öffentliche Dashboards, laufende Nummern. `grafanaAnswerCheck` prüft
  Antworten: Momentaufnahmen und die Liste der Dashboards samt Inhalt (ohne das Lastdashboard).
- Ändernde Aufrufe: nur Felder, die eine Datenquelle bezeichnen (`grafana_refs.go`). Grafana liest nur den ersten
  JSON-Wert; was nicht genau ein gültiger JSON-Wert ist, wird deshalb abgelehnt. YAML nur unter `/apis/` und `/api/convert/`,
  hochgeladene Dateien einzeln (Bilder oder vollständig lesbar).
- Je geprüftem Aufruf höchstens 10 s und 100 Rückfragen bei Grafana, höchstens vier große Inhalte gleichzeitig.
- Bilder (`/render/…`) ruft Grafana am Durchreicher vorbei ab: nur mit Bearbeitungsrecht und nur, wenn der Inhalt vorher
  feststeht (Dashboard ohne wählbare Datenquelle, Momentaufnahme, öffentliches Dashboard).

Bekannte Grenzen:

- **Rücksetzen auf ein älteres Programm:** Dessen Start gibt `pdh_grafana` wieder Leserecht auf `server_load_*`, und sein
  Durchreicher kennt die Sperre der Auslastung nicht. Solange es läuft, können Grafana-Bearbeiter die Messwerte lesen
  (keine Personendaten). Der nächste Start des neuen Programms entzieht die Rechte selbst (`EnsureReader`, bei jedem Start).
- Aus einer Kopie des Lastdashboards unter anderem Namen ist der Aufbau (ohne Werte) für Bearbeiter lesbar.
- Zwischen der Prüfung eines öffentlichen Dashboards und seiner Abfrage kann jemand das Dashboard ändern.
- Wer ein Recht hat und Werte vor dem Speichern des Dashboards aufnimmt, ohne dass der Abfragetext das Schema nennt,
  bekommt keine Kennzeichnung für diese Werte.
- Das PDH selbst setzt Kennwörter der Datenbankbenutzer beim Start per `ALTER ROLE`; ohne Superuser-Recht lässt sich die
  Anweisungsprotokollierung dafür nicht abschalten (bei allen Rollen gleich, unverändert).
