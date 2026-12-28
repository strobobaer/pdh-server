# Serverauslastung Stufe 3: Grafana-Dashboard (0.82.471)

Entwurf: `../specs/2026-12-26-serverauslastung-design.md`, „Widget und Grafana“.

1. Migration 539: Schema `stat_load` (Sichten `servers`, `minute`, `hour`, Funktion `series` wählt Minuten- oder
   Stundenwerte), Kachel „Serverauslastung“, Leserecht von `pdh_grafana` auf `server_load_*` entziehen.
2. Leserolle `pdh_stat_load` (nur `stat_load`), Kennwort aus `PDH_GRAFANA_DB_PASSWORD` abgeleitet – damit reicht
   das Kennwort einer anderen Datenquelle nicht. `grafanadb`, `install-grafana.sh`.
3. Durchreicher: Recht `system.load_view` für Dashboard und Datenquelle; Sperren auch für neue Abfrage-API,
   Alarme, Momentaufnahmen und öffentliche Dashboards. Kachel, Widget und Wandbildschirm ebenso.
4. Datenquelle legt das PDH selbst in Grafana an (Muster der Abteilungs-Datenquellen): kein Grafana-Neustart,
   gilt nach Update und Rollentausch. Dashboard liegt im vorhandenen Ordner „PDH“ (wird selbst nachgeladen).
5. Handbuch, Änderungsprotokoll, AGENTS.md.
