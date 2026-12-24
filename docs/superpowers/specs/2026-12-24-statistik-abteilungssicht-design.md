# Statistik: jeder sieht nur die eigene Abteilung – Kurzentwurf

Stand 24.12.2026. **Nur Entwurf, noch nicht gebaut.** Ersetzt die Festlegung vom 22.12.2026 („wer die Statistik
sehen darf, sieht alle Abteilungen“) und konkretisiert Paket G4 aus `2026-12-22-bereichs-dashboards-grafana-design.md`.
Entscheidung des Anwenders 24.12.2026: Der Rest sieht nur die eigene Abteilung.

## Wer sieht was

| Person | Sicht |
|---|---|
| mit „Statistik: Dashboards bearbeiten“ (Administrator, Bereichsadministratoren, Instandhaltungsleiter) | alle Abteilungen |
| mit „Statistik ansehen“ | eigene Abteilung samt Unterabteilungen |
| ohne eigene Abteilung | keine Zahlen |
| Wandbildschirm | wie bisher nur ausdrücklich freigegebene Dashboards, alle Abteilungen |

## So wird die Grenze gezogen

Die Grenze sitzt in der Datenbank, nicht in Grafana. Ein Filter im Dashboard ließe sich umgehen.

- Je Abteilung ein Nur-Lese-Benutzer `pdh_stat_d<Nummer>`. Eine Tabelle ordnet ihm seine Abteilungen zu.
- Die Sichten in `stat` filtern nach dem angemeldeten Datenbankbenutzer. Die Dashboards bleiben unverändert.
- Je Abteilung eine Datenquelle in Grafana, vom PDH über die Grafana-Schnittstelle angelegt (ohne Neustart).
- Der Durchreicher ersetzt bei Betrachtern die Datenquelle „PDH Statistik“ durch die der eigenen Abteilung und
  lehnt jede andere ab.

Voraussetzung: Der Datenbankbenutzer des PDH darf Benutzer anlegen (`CREATEROLE`, ab PostgreSQL 16 nur für selbst
angelegte). Das richtet `install-grafana.sh` einmalig ein. Ohne dieses Recht sehen Betrachter keine Zahlen.

## Offene Punkte (mit Empfehlung)

1. Anlagen ohne Abteilung: nur für Personen mit Sicht auf alle Abteilungen. **Empfohlen: ja.**
2. Gebuchte Stunden: nach der Abteilung der buchenden Person oder der Anlage? **Empfohlen: Person**, weil viele
   Buchungen keine Anlage haben.
3. Einmalig `CREATEROLE` für den PDH-Benutzer auf `pipi`. **Empfohlen: ja.**
