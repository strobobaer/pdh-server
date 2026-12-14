# Übergabe: Inventur Paket A – Nachweis (Stand 14.12.2026)

## Ziel
Inventur so festschreiben, dass sie als Nachweis taugt. Reihenfolge des Anwenders vom 09.12.: Absenden am Handy, Pakete
137–141, **Inventur A**, danach SSO (`D:/pdh-sso`). Die ersten beiden sind auf `main`.

## Unterlagen (vom Anwender entschieden)
- Entwurf (bindend): `docs/superpowers/specs/2026-12-09-inventur-nachweis-design.md`, Entscheidungen in Abschnitt 9a
- Plan: `docs/superpowers/plans/2026-12-09-inventur-nachweis.md` (9 Aufgaben)

## Stand (14.12.2026, erster Schritt erledigt)
- Arbeitsordner `D:/pdh-inventur`, Branch `feature/inventur-nachweis`, lokal, nicht gepusht.
- Aufgaben 1–3 fertig, `origin/main` 0.82.172 (0617d6a4) eingemergt, Migration jetzt
  `282_inventur_nachweis`. Die Rechtsquellen (Aufgabe 8) bekommen 283.
- Tests gegen die Labor-Datenbank `pdh_test_inv282` (Container `pdh-lab-mssql-postgres-1`,
  Port 54330): `go test ./...` grün, Integrationstests grün bis auf das schon vorher rote
  `TestUUIDv7Policy` (alte Tabellen). `pdh_test_inv` hat noch die alte Nummer 277 – nicht benutzen.
- Neu gegenüber dem Entwurf: Buchungen der Betriebsmittelausgabe lassen sich nicht stornieren
  (`ErrStornoBM`), sonst blieben offene Menge und Kosten stehen. Entscheidung des Anwenders offen,
  ob ein Storno auch die Ausgabe zurücknehmen soll.
- Wer in Tests eine Inventur von Hand anlegt, muss auch `inventory_session_nodes` füllen.
- Offen: Aufgaben 4–9 (Kern Inventur, Wiederherstellung und Siegel, PDF, Seiten, Rechtsquellen
  und Handbuch, Schlussprüfung). Version: nächste Korrekturversion über `main` (heute 0.82.173).

## Nächster Schritt
Aufgabe 4 des Plans (Kern Inventur).

## Regeln
- Sparbetrieb (09.12.): ein Bauender, Prüfung mit Codex und einem günstigen Gegenprüfer.
- Web-Integrationstests dauern rund 18 Minuten: `-timeout 45m`, im Hintergrund, Dauer vorher nennen.
- Merge nur bei grüner Schlussprüfung und grünen Tests; 10.10.0.202 nur durch den Anwender.
