# Terminal-Assistent Paket 2 – Bauplan (0.82.198, vorläufig)

Entwurf: `docs/superpowers/specs/2026-12-05-terminal-assistent-design.md` (Abschnitte 4, 7, 11). Vorbild:
`docs/superpowers/plans/2026-12-05-terminal-assistent-paket1.md`. Keine Migration, kein neues Recht
(Schalter `fn_vorgaenge` und `fn_wartungen` gelten weiter, Rechte der Altwege bleiben).

## Schnitt

Gebaut wird zuerst, was der Entwurf für Paket 2 vorn nennt: **Vorgänge + Vorgangsleiste, Fertigstellen im
Rahmen, Wartungen starten/fertig melden**, dazu der Befund aus Paket 1 (Querformat 844x390). Zeiterfassung
(„Wer bist du?“), Schichtplan als Anzeige und HMI-Auswahl folgen nur, wenn Platz bleibt (siehe Bericht).

Angenommen (Empfehlungen des Entwurfs, Abschnitt 9/11): Wartungen starten und fertig melden am Terminal
(Frage 4 = ja); Kacheln wie heute nach „Neu“, Rückkehr zur Startseite (Frage 2); Rüsttaste/Grund ohne
„Prüfen“ (nicht berührt); Material bleibt der Sprung ins PDH (Frage 3).

## Aufgaben

1. **Server: Daten des Vorgangs-Assistenten** – `internal/web/terminal_wizard_vorg.go`: Eintrag
   `terminalVorgWizard` für `vorgaenge` (Störung, Ticket, Aufgabe; Schalter `vorgaenge`) und `wartung`
   (Wartungsaufträge; Schalter `wartungen`); Anfangsdaten `vorg` in `terminalWizData` (Reiter, Vorgänge
   mit Rechten je Zeile, Personenauswahl, Betriebsart, Vorwahl `?sel=`), Leseroutes `…/liste` (Neuladen) und
   `…/detail?sel=` (Beschreibung, Fälligkeit, Grund der Sperre). Sicht und Rechte wie Leiste und Vorgangsseite
   (`vorgActorFor`, `vorgCan`, `vorgLoad`). Test: `terminal_wizard_vorg_integration_test.go`.
2. **Server: JSON-Schreibwege** – `start`, `warten`, `beenden`, `ergaenzen` antworten bei
   `Accept: application/json` mit Schritt und Text, genau einmal je Einmal-Kennung und Vorgang
   (`terminalWizOnce`), mit Personenprüfung `tw_person`; ohne Accept unverändert Weiterleitung. `beenden`
   liefert für Störung/Ticket/Wartung das Token (`token`, `who`, `pre`) im JSON. Tests: JSON, Doppel,
   Spiegel/Wartung, Recht, Person.
3. **Skript: Definition `vorgaenge`/`wartung`** in `web/static/terminal-wizard.js` (ohne Schritt „wo“):
   Schritte `vorgang` (Reiter Meine/Störungen/Tickets/Aufgaben, blättern) → `aktion` (Starten, Warten, Fertig
   melden, Ergänzen – nur Erlaubtes, sonst „Nur Ansicht – Karte vorhalten“) → `personen` (Starten, Mehrfachwahl)
   bzw. `text` (Ergänzen) bzw. `wer` (ohne Karte) → Senden. „Warten“ ein Tippen. Skripttests mit node.
4. **Fertigstellen im Rahmen** – Seite bindet den Abschluss-Assistenten ein; nach dem Token öffnet
   `pdhComplete` ihn als Rahmen unter dem Kopf (kein Fenster, Schrittanzeige im Kopf), Rückkehr zur Startseite.
5. **Verlinkung** – Vorgangsleiste und Kacheln „Vorgänge“/„Wartungen“ führen in den Assistenten; die Fenster
   `?sel=&act=` und die Listenseiten bleiben als Rückweg, sind aber nicht mehr verlinkt. „In PDH öffnen“ bleibt
   bei den Wartungen als Aktion.
6. **Befund Paket 1** – Querformat 844x390: Feld „Kürzel/Name (freiwillig)“ im Prüfschritt voll sichtbar.
7. **Handbuch, Änderungsprotokoll, Version** – Kapitel „Anlagenterminal“ + Skizze, `CHANGELOG.md`, `VERSION`.
8. **Prüfung** – `go build`, `go vet` (auch `-tags integration`), betroffene Pakete, voller Lauf im Hintergrund,
   Browserprüfung (Edge, 320/390/844x390/1024/1366, hell/dunkel).
