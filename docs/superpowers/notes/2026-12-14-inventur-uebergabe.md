# Übergabe: Inventur Paket A – Nachweis (Stand 14.12.2026)

## Ziel
Inventur so festschreiben, dass sie als Nachweis taugt. Reihenfolge des Anwenders vom 09.12.: Absenden am Handy, Pakete
137–141, **Inventur A**, danach SSO (`D:/pdh-sso`). Die ersten beiden sind auf `main`.

## Unterlagen (vom Anwender entschieden)
- Entwurf (bindend): `docs/superpowers/specs/2026-12-09-inventur-nachweis-design.md`, Entscheidungen in Abschnitt 9a
- Plan: `docs/superpowers/plans/2026-12-09-inventur-nachweis.md` (9 Aufgaben)

## Stand
- Arbeitsordner `D:/pdh-inventur`, Branch `feature/inventur-nachweis`, lokal, nicht gepusht.
- Committet: Aufgaben 1–3 (Migration 277, `testdb.PurgeStock`, Kern Lager, Storno, Bereichssperre, Löschwege).
  Seit dem Anhalten am 09.12. nicht neu getestet oder geprüft.
- Nicht committet: `internal/web/core_lager_integration_test.go`,
  `internal/modules/inventory/core_lager_integration_test.go` (Tests zu Aufgabe 3; ob sie grün sind, ist offen).
- Offen: Aufgaben 4–9 (Kern Inventur, Wiederherstellung und Siegel, PDF, Seiten, Rechtsquellen und Handbuch,
  Schlussprüfung).

## Vor dem Weiterbauen
- `origin/main` steht auf 0.82.172 (0617d6a4); der Branch liegt rund 200 Commits dahinter.
- **Migrationsnummern kollidieren:** `main` hat `277_checklist_service` und geht bis 281. Aus 277 wird 282, die geplante
  278 (Rechtsquellen, `legal.*`) wird 283; `migrations/checksums.txt` anpassen.
- Version: nächste Korrekturversion über `main` (heute 0.82.173). Die Nummern im Entwurf sind überholt.

## Erster Schritt
Die zwei Testdateien ansehen und committen, `origin/main` einmergen, Migration umnummerieren, mit eigener Labor-Datenbank
bauen und die Tests zu den Aufgaben 1–3 laufen lassen. Erst danach Aufgabe 4.

## Regeln
- Sparbetrieb (09.12.): ein Bauender, Prüfung mit Codex und einem günstigen Gegenprüfer.
- Web-Integrationstests dauern rund 18 Minuten: `-timeout 45m`, im Hintergrund, Dauer vorher nennen.
- Merge nur bei grüner Schlussprüfung und grünen Tests; 10.10.0.202 nur durch den Anwender.
