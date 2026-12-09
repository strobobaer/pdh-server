# Plan: Inventur Paket A – Nachweis

Grundlage: `docs/superpowers/specs/2026-12-09-inventur-nachweis-design.md` (bindend, samt FE-1 bis FE-45 und
Abschnitt 9a „Entscheidungen des Anwenders“). Branch `feature/inventur-nachweis`, Arbeitsordner `D:/pdh-inventur`.

Abweichung: Migrationsnummern ab **277** (271–276 reserviert). 277 = Inventur-Kern (Schema, Altdaten, Auslöser),
278 = Rechtsquellen und Rechte `legal.*` samt Muster-Inventurrichtlinie. Weitere bei Bedarf (279 …).
Version vorläufig 0.82.137 (nächste Korrekturversion über `origin/main` 0.82.136), Merge-Nummer legt der Anwender fest.

Reihenfolge (jede Aufgabe endet mit grünem `go build ./...`, `go vet`, betroffenen Tests und einem Commit):

1. **Migration 277** (Spec B1–B9, Aufgaben 1–2): Schema, Altdaten nachtragen, dann FKs RESTRICT und Auslöser (FE-5 bis FE-8,
   FE-17, FE-29, FE-31, FE-40, FE-18/30), Funktionen `pdh_local_tz`, `pdh_fiscal_*`, `pdh_stock_at`,
   `pdh_open_stocktake_for`, Sicht `stock_consumption`, Rückbuchungs-Auslöser neu (FE-23), Recht `inventory.audit` (FE-36),
   `migrations/checksums.txt`. Tests auf SQL-Ebene.
2. **Testhelfer `PurgeStock` und Testumstellung** (Aufgabe 10): alle Tests, die Bewegungen/Inventuren/Vorgänge mit Bewegungen
   löschen oder ändern, über den Helfer bzw. echte Buchungswege; Wächtertest; Lasttest ohne Material (FE-44).
3. **Kern Lager** (Aufgabe 3, 5): Preis in `bookTx`/`BMBook`, `consume` statt UPDATE, Materiallisten und Verbrauchsabfragen (R2),
   Storno, `reason`, `inventory` nur aus Zählung, Bereichssperre in Go (inkl. Kopieren/Verschieben), `recmove` mit Freigabe,
   Löschwege (F5: verwerfen und archivieren), Anhang-Löschsperre.
4. **Kern Inventur** (Aufgabe 4): Nummer, Zähleinträge (Seite, Fenster→Weiterleitung, Schnittstelle), Bestätigung (F3 mit
   Ausnahmegrund), Buchen mit `count`/`inventory`, Abbrechen mit Grund und Rechten (F2), Storno der Inventur, Ereignisse.
5. **Wiederherstellung, Siegel, Nachläufe** (Aufgaben 6, 8): `restoreDatabase`, Tagessiegel, Nachlauf Protokolle.
6. **PDF** (Aufgabe 8): Zählliste, Protokoll, Storno-Nachtrag, Scan-Upload.
7. **Seiten** (Aufgabe 7): Liste aller Inventuren, Zählliste, Lagerbewegungen, Inventar zum Stichtag, Lagerbuch prüfen,
   zuletzt gezählt, Geschäftsjahr-Feld; Kennungen, Rechte, beide Rahmen, Stile, i18n.
8. **Rechtsquellen, Handbuch, Protokoll** (Aufgabe 9): Migration 278, Seiten Wissen › Rechtsquellen, Handbuchkapitel,
   CHANGELOG, VERSION.
9. **Schlussprüfung:** `go vet ./...`, `go test ./...`, `-tags integration` gegen eigene Labor-DB, Browserprüfung, Bericht.
