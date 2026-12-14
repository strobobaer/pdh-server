# Übergabe: Inventur Paket A – Nachweis (Stand 14.12.2026)

## Ziel
Inventur so festschreiben, dass sie als Nachweis taugt. Reihenfolge des Anwenders vom 09.12.: Absenden am Handy, Pakete
137–141, **Inventur A**, danach SSO (`D:/pdh-sso`). Die ersten beiden sind auf `main`.

## Unterlagen (vom Anwender entschieden)
- Entwurf (bindend): `docs/superpowers/specs/2026-12-09-inventur-nachweis-design.md`, Entscheidungen in Abschnitt 9a
- Plan: `docs/superpowers/plans/2026-12-09-inventur-nachweis.md` (9 Aufgaben)

## Stand (14.12.2026, Aufgabe 5 fertig)
- Arbeitsordner `D:/pdh-inventur`, Branch `feature/inventur-nachweis`, lokal, nicht gepusht.
- Aufgaben 1–4 fertig, `origin/main` 0.82.172 eingemergt, Migration `282_inventur_nachweis`
  (bei Aufgabe 4 geändert). Die Rechtsquellen (Aufgabe 8) bekommen 283.
- Zusätzlich auf Wunsch des Anwenders gebaut: Sonderrecht `inventory.storno` (nur admin und
  `inventory.admin`), Storno nimmt Betriebsmittelausgaben samt Kosten zurück, Berichtigen von
  Person, Kostenstelle und Anlage (`inventory.correct`).
- Tests: Labor-Datenbank `pdh_test_inv282b` (ältere `pdh_test_inv*` passen nicht mehr).
  Voller Web-Integrationslauf grün (14.12.), `go test ./...` grün, sonst nur das vorher rote
  `TestUUIDv7Policy`.
- Aufgabe 5 fertig: Wiederherstellung (`restore_ledger.go`), Tagessiegel (`internal/core/ledger`,
  Lauf 02:40 und nach dem Start), Nachlauf Protokolle (`ledger_jobs.go`). 282 hat neue Indizes –
  Labor-Datenbank jetzt `pdh_test_inv282c`.
- Noch nicht gemacht: unabhängige Prüfung (Codex und Gegenprüfer), nichts im Browser angesehen.

## Offen
- Aufgabe 6: `Handler.stocktakeProtocol` setzen (Anhang in der übergebenen Transaktion, `sha256`
  gleich beim Anlegen) und nach Buchen, Abbrechen und Storno `ensureStocktakeProtocol` aufrufen.
- Aufgabe 7: Seite „Lagerbuch prüfen“ auf `ledger.Verify` (abweichende und fehlende Tage, Lücke
  nach Wiederherstellung).
- Aufgaben 6–9 (PDF, Seiten, Rechtsquellen und Handbuch,
  Schlussprüfung).
- **Aufgabe 7 mit Storno-Knopf** an den Lagerbewegungen (heute nur die Route, Anwender erreicht
  das Storno nicht).
- Aufgabe 8: Handbuch zu Sonderrecht, Betriebsmittel-Storno, Berichtigen; altes Inventur-Fenster
  ist entfallen. Nach dem Berichtigen zeigen die Lagerbewegungen weiter die alte Person/Anlage.
- Eigene Pakete danach (Wünsche 14.12.): Betriebsmittel mit Rückgabedatum; Reiter „Ersatzteile“
  mit Stückliste am Anlagenstamm (Einzelheiten im Gedächtnis `bm-rueckgabedatum`,
  `anlagen-stueckliste`).

## Nächster Schritt
Aufgabe 6 (PDF).

## Regeln
- Sparbetrieb (09.12.): ein Bauender, Prüfung mit Codex und einem günstigen Gegenprüfer.
- Web-Integrationstests dauern rund 18 Minuten: `-timeout 45m`, im Hintergrund, Dauer vorher nennen.
- Merge nur bei grüner Schlussprüfung und grünen Tests; 10.10.0.202 nur durch den Anwender.
