# Übergabe: Inventur Paket A – Nachweis (Stand 14.12.2026)

## Ziel
Inventur so festschreiben, dass sie als Nachweis taugt. Reihenfolge des Anwenders vom 09.12.: Absenden am Handy, Pakete
137–141, **Inventur A**, danach SSO (`D:/pdh-sso`). Die ersten beiden sind auf `main`.

## Unterlagen (vom Anwender entschieden)
- Entwurf (bindend): `docs/superpowers/specs/2026-12-09-inventur-nachweis-design.md`, Entscheidungen in Abschnitt 9a
- Plan: `docs/superpowers/plans/2026-12-09-inventur-nachweis.md` (9 Aufgaben)

## Stand (14.12.2026, Aufgabe 6 fertig)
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
- Aufgabe 6 fertig: Zählliste, Protokoll, Storno-Nachtrag und Scan-Upload
  (`internal/web/stocktake_pdf.go`, `stocktake_docs.go`; Abschnitt „Nachweis“ auf der Seite der
  Zählliste, Menüband-Gruppe „Drucken“). PDF mit fpdf und den Go-Schriften aus `golang.org/x/image`
  (ș, ğ, Kyrillisch), keine neue Abhängigkeit. Dateien unter `uploads/stocktake` (unter `/uploads`
  gesperrt, nicht nach Nextcloud). Keine Migration, kein neues Recht. Die im PDF gedruckte Prüfsumme
  geht über die Protokolldaten (eine Datei kann ihre eigene nicht enthalten); die der Datei steht am
  Anhang und wird beim Ansehen geprüft. PDF nur deutsch.
- Entscheidung dabei, noch vom Anwender zu bestätigen: Scan hochladen mit `inventory.book` an allen Orten, in jedem Stand der Inventur.
- **Original und Kopie** (Anwender 14.12., gebaut; Einzelheiten Entwurf 9a): ersetzt die Regel
  „nachträglich nur, wer hätte buchen dürfen“. Ein Weg für alle Ausgaben (`serveStocktakeFile`),
  Stempel mit pdfcpu (`stocktake_stamp.go`), Original im Verlauf als `printed` (keine Migration).
  Ins Handbuch mit Aufgabe 8 (auch: verschlüsselte, geschützte oder beschädigte Scans werden
  schon beim Hochladen abgelehnt).
- Noch nicht gemacht: unabhängige Prüfung (Codex und Gegenprüfer), nichts im Browser angesehen.

## Offen
- Wer nur `inventory.audit` hat, darf die Unterlagen über ihre Adresse ansehen, erreicht die Seite
  der Inventur aber noch nicht (FE-27) – mit Aufgabe 7 lösen.
- Aufgabe 7: Seite „Lagerbuch prüfen“ auf `ledger.Verify` (abweichende und fehlende Tage, Lücke
  nach Wiederherstellung).
- Aufgaben 7–9 (Seiten, Rechtsquellen und Handbuch, Schlussprüfung).
- **Aufgabe 7 mit Storno-Knopf** an den Lagerbewegungen (heute nur die Route, Anwender erreicht
  das Storno nicht).
- Aufgabe 8: Handbuch zu Zählliste, Protokoll, Nachtrag und Scan; Sonderrecht, Betriebsmittel-Storno, Berichtigen; altes Inventur-Fenster
  ist entfallen. Nach dem Berichtigen zeigen die Lagerbewegungen weiter die alte Person/Anlage.
- Eigene Pakete danach (Wünsche 14.12.): Betriebsmittel mit Rückgabedatum; Reiter „Ersatzteile“
  mit Stückliste am Anlagenstamm (Einzelheiten im Gedächtnis `bm-rueckgabedatum`,
  `anlagen-stueckliste`).

## Nächster Schritt
Aufgabe 7 (Seiten), darin der Storno-Knopf an den Lagerbewegungen.

## Regeln
- Sparbetrieb (09.12.): ein Bauender, Prüfung mit Codex und einem günstigen Gegenprüfer.
- Web-Integrationstests dauern rund 18 Minuten: `-timeout 45m`, im Hintergrund, Dauer vorher nennen.
- Merge nur bei grüner Schlussprüfung und grünen Tests; 10.10.0.202 nur durch den Anwender.

## Testlauf nach Aufgabe 6 (14.12.2026)
Voller Web-Integrationslauf auf `pdh_test_inv282c`: nur `TestPeopleTreeSightIntegration` rot – auf der frischen
Datenbank `pdh_test_inv282d` grün. Ursache sind angesammelte Testbenutzer (über 800) in der alten Datenbank.
Für weitere Läufe `pdh_test_inv282d` nehmen.
