Aufgabe 1: gebaut (0acbd98..5e819d0) – Module task und maintenance_task im Kommentar-Baustein, Migration 263 work_comments, Schreibrecht über canWriteAction, 423 bei archiviert.
Ruling: Migration 263 vorläufig (nächste freie nach 262), IDs mit pdh_uuid_v7() – UUID-Regel – bei Kollision beim Merge umnummerieren.
Ruling: Archivprüfung (423) zusätzlich im Handler (recordArchived) für alle Kommentar-Module – Doppelschutz zur Middleware – Kosten falls falsch: keine, gleiche Entscheidung wie Middleware.
Ruling: Die Version 0.82.130/CHANGELOG nicht in Aufgabe 1 angefasst (kein sichtbarer Effekt bis Aufgabe 3) – bleibt für Aufgabe 10.
Aufgabe 2: gebaut (5e819d0..70f9876) – work_feed.go mit loadWorkFeed (sechs Abschnitte, Sicht wie WorkBrief, 404-Fehler errFeedNotFound), Tests grün.
Ruling: Ursache/Lösung werden an Leerzeilen in Einträge zerlegt, Kopf "TT.MM.JJJJ[ HH:MM] Name:" liefert Zeit und Person (Format der Aufgabe 4 muss dazu passen) – Plan nennt die Trennzeile erst in Aufgabe 4 – Kosten falls falsch: Einträge ohne Zeit/Person, nur Anzeige.
Ruling: Chat und Verknüpfungen ohne Weitere-laden (linkChat/linkRecordsScoped haben feste Grenzen 30/100); Verlauf liest bis historyCap und kürzt – wenig Einträge, keine Kosten.
Ruling: Rüstzeiten (setup) haben keinen Baustein, errFeedNotFound – Plan: Rüstzeiten haben keinen Baustein.
Ruling: feedWriteKind{Key,Label} und Kinds/CanComplete schon in Aufgabe 2 befüllt (action,comment,cause,resolution) – Aufgabe 4 darf sie anpassen.
Aufgabe 3: gebaut (70f9876..088d799) – Route GET /work/{kind}/{id}/feed (WorkFeed, ?sec=&n=), Vorlage wa-feed/wa-feed-section, Schilder und Token --chat (accent2) in pdh.css/tokens.css, Tests grün.
Ruling: Feed-CSS liegt in pdh.css (überall geladen), nicht in worktree.css – das Fragment kann auch im klassischen Rahmen erscheinen – Kosten falls falsch: Regeln verschieben.
Ruling: Token --chat = var(--accent2) statt eigener Farbwerte – folgt Stil/Hell-Dunkel automatisch – Kosten: ggf. eigener Wert.
Ruling: workFeedData.Desc (volle Beschreibung) ergänzt; Route braucht kein Eintrag in pageExtraUses (Test verlangt es nicht).
Aufgabe 4: gebaut (088d799..aefc005) – POST /work/{art}/{id}/feed (work_feed_write.go): Kommentar/Maßnahme über vorhandene Dienste, Ursache/Lösung per einer SQL-Anweisung mit Verlaufszeile, Eingabezeile im Baustein, Tests grün.
Ruling: Einträge in Ursache/Lösung werden mit Leerzeile (nicht einfachem Zeilenumbruch wie im Plan) getrennt, Leerzeilen im Text zu einem Umbruch – feedSplitCause aus Aufgabe 2 zerlegt an Leerzeilen – Kosten falls falsch: Anzeige als ein Eintrag.
Ruling: Feld und POST nur bei offenem Vorgang (d.Kinds leer sonst, 409) – Plan: erledigt = kein Feld – Kosten: Kommentar an erledigtem Vorgang nur über Detailseite.
Ruling: Mirror-Schreibsperre und Doppelabsende-Sperre laufen als globale Middleware (MirrorMiddleware, RequestOnceMiddleware), nicht im Handler; kein eigener Spiegel-Test – Kosten: keiner.
Ruling: Wartung: Maßnahme direkt in maintenance_task_actions (kein Dienst), Ursache/Lösung 409; art=solution wird als resolution akzeptiert.
Aufgabe 5: gebaut (aefc005..ce2e7b0) – pdh-feed.js (open/close/wide, veraltete Antworten verworfen), Lesebereich ab 1200 px in pdh-tree.js mit Neuaufbau beim Breitenwechsel, Skripttest und Verdrahtungstest grün.
Ruling: Lesebereich-Wirt (aside.wa-reader) wird von pdh-tree.js per JS an .wt angehängt statt in den Vorlagen – so kein Eingriff in klassische Goldens und beide Rahmen – Kosten falls falsch: Wirt in die Vorlage verschieben.
Ruling: Die Kurzansicht (/brief) wird weiter geladen, aber nur für die Menüband-Gruppen; Meldungen kommen aus /feed – Plan: Band-Austausch bleibt unverändert – Kosten: eine Anfrage mehr je Klick.
Ruling: Browserprüfung (Plan Step 5) nicht ausgeführt, nur Skript- und Verdrahtungstests – braucht laufenden Server; für die Schlussprüfung offen.
Aufgabe 6: gebaut (ce2e7b0..cd5cf49) – Lesebereich unter dem Board (pdh-board.js setupReader): Klick auf Titel liest, Auswahl hat Vorrang, mehrere zeigen die Zahl, Strg-Klick/Doppelklick öffnen Detail; pdh-feed.js jetzt im neuen Rahmen immer geladen; Skripttest mit DOM-Attrappe.
Ruling: Wirt wird per JS unter dem Board angelegt (nicht in work_board.gohtml) und Boards über .wa-board gefunden – jede Änderung am Board-Markup verändert das klassische Golden classic_work_work_board – Kosten falls falsch: Wirt in Vorlage plus Golden neu.
Ruling: Im neuen Rahmen öffnet ein Klick auf den Kartentitel den Lesebereich statt der Detailseite (Detail: Strg/Umschalt-Klick, Doppelklick, Knopf Öffnen im Lesebereich) – analog Liste (Klick = Kurzansicht) – Kosten: Gewohnheit.
Ruling: Browserprüfung (Handy-Breite) nicht ausgeführt, nur Skript- und Vorlagentests.
Aufgabe 7: gebaut (cd5cf49..b99c12e) – Reiter Vorgänge der Anlage: Klick auf Zeile öffnet Meldungen unter der Liste (data-feed-kind nur im neuen Rahmen, Delegation in pdh-feed.js), Tests grün.
Ruling: Cockpit-Widgets haben keine Vorgangsliste (nichts gefunden) – nur der Reiter Vorgänge umgesetzt – Kosten: Cockpit später nachziehen.
Ruling: data-feed-Attribute nur bei Symbols (neuer Rahmen), weil das klassische Fragment-Golden unverändert bleiben muss.
Ruling: Browserprüfung nicht ausgeführt, nur Vorlagen-/Verdrahtungstests.
Aufgabe 8: gebaut (b99c12e..d476d6f) – Kacheln der Startseiten-Listen (list_mine/faults/maintenance) öffnen im neuen Rahmen die Meldungen (data-feed-*, widgetBody.Feed), Leitstand nicht umgesetzt.
Ruling: Leitstand (global_dashboard.gohtml) nicht umgesetzt – eigene Seite ohne tokens.css/pdh.css/pdh-feed.js, Kurzsitzung braucht Kopf im Fragment-Aufruf – Kosten: Folgeaufgabe mit eigenem Feed-Stil und Authorization-Option in pdhFeed.open.
Ruling: Klick auf Kachel liest, Strg/Umschalt/Mittelklick/Doppelklick öffnen die Seite – wie Liste/Board – Kosten: Gewohnheit.
Ruling: Browserprüfung nicht ausgeführt, nur Vorlagen-/Skriptverdrahtungstests.
Aufgabe 8 Korrektur 1: d476d6f..e2bf4e1 – Leitstand mit Baustein (angemeldet/Karte-Token, Gast nie), pdh-feed.css, Verweis Öffnen an Kacheln, Skript- und Rahmentests
Aufgabe 8 Korrektur 2: e2bf4e1..2e36c5a – Token der Fertigmeldung gilt für /work/<art>/<id>/feed des eigenen Vorgangs, JS prüft Status bei Hinzufügen/Weitere laden
Aufgabe 9: gebaut (2e36c5a..e7269e0) – Frage "Vorgang jetzt beenden?" nach einer Lösung (pdhFeed.ask, Dialog im Baustein, data-can-complete/data-posted vom Server), Tests grün.
Ruling: pdhComplete bekommt kein pre mit der Lösung – pre sind vorzuwählende Personen (Array), die Lösung steht schon am Vorgang – Kosten falls falsch: Assistent ohne Vorbelegung, nur Komfort.
Ruling: CanComplete jetzt wie die Taste Fertigstellen im Menüband (Bearbeiten-Recht der Art am Datensatz oder completionInvolved) statt nur CanWrite – Plan nennt genau diese Regel – Kosten: Beteiligte ohne Schreibrecht sehen die Frage nicht.
Ruling: Archiv-Fall nicht als Integrationstest mit offenem Status prüfbar (archived_at wird bei offenem Status zurückgesetzt) – nur erledigt+archiviert getestet.
Ruling: Browserprüfung nicht ausgeführt, nur Skript-, Vorlagen- und Integrationstests.
Aufgabe 9 Korrektur 1: e7269e0..cf4b7f3 – Lösung als Vorbelegung (data-text, opts.comment) an den Fertigstellen-Assistenten; Ursache bewusst nicht.
Aufgabe 10: gebaut (cf4b7f3..3754f8c) – Handbuch-Abschnitt Meldungen lesen/ergänzen/Lösung beenden mit Skizze, CHANGELOG 0.82.130, VERSION, AGENTS.md Punkt 73; voller Lauf nur bekannte rote Tests.
Ruling: Kein neues Handbuch-Kapitel, Abschnitt work-feed im Kapitel Tickets (work-tree) – helpChapterIDs unverändert – Kosten falls falsch: Abschnitt verschieben.
Ruling: Browserprüfung nicht ausgeführt – kein Prüfserver ohne Zugangsdaten des Anwenders gestartet – für die Schlussprüfung offen.


## Schlusskorrektur

Ruling (Leiter, Codex 1): Die Kurzsitzung am Leitstand ist eine Person, kein Gast. Der Lesebereich mit Token bleibt erlaubt, aber ohne Chat.

- W1 behoben: Abschluss überschreibt Ursache/Lösung nicht mehr (`feedtext.ResolutionForClose`, CASE für die Ursache; Lösung wird mit „TT.MM.JJJJ HH:MM Name: Text“ angehängt, außer sie gleicht dem letzten Eintrag). Test `TestWorkFeedCloseKeepsCauseAndResolution`, `feedtext_test.go`.
- W2 behoben: Chat-Abschnitt entfällt bei Token (`boardCompleteClaims`), Meldungen mit Token tragen den Vermerk `terminalViaNote`.
- W4 behoben: Meldungen, „%d Zeichen“-Satz, Ursache/Lösung-Beschriftungen, Fehlerantworten ohne htmx und Leitstand-Beschriftung über `tr`/`t`; 12 Schlüssel in en/ro/tr/mk.
- Codex 2 behoben (Verweise): Links im Baustein prüfen Ansichtsrecht der Art und Bau-Sperre des Ziels (`linkTargetOf` + `canViewRec`). Verlauf: verworfen – gleiche Regel wie die Detailseite (`queryHistory`), kein eigener Weg.
- Codex 3 behoben: alle direkten Schreibwege (Kommentar Störung/Aufgabe/Wartung, Maßnahme Wartung, Ursache/Lösung) in einer Transaktion mit SELECT … FOR UPDATE und erneuter Prüfung offen/nicht archiviert (`feedLocked`; 423/409). Ticket-Kommentar und Fault/Ticket-Aktion bleiben auf den Diensten (Sperre über fremde Verbindungen würde verklemmen).
- Codex 4 behoben: htmx-POST auf archivierten Vorgang zeigt die Meldung (`.Error` auch außerhalb des Formulars); Test `TestWorkFeedSchlusskorrektur`.
- Codex 5 behoben: Fetch-Weg sendet `X-PDH-Once`; bei verlorener Antwort bleibt das Formular gesperrt mit Hinweis und Knopf „Stand neu laden“; DOM-Test.
- Codex 6 behoben: höchstens 1000 Einträge, darüber kein Knopf, Hinweis „Gezeigt werden die neuesten 1000 Einträge.“
- Codex 7 behoben: Verweis „Öffnen“ ist Teil der Vorlage (`?link=1`), bleibt nach POST/Abweisung; DOM- und Integrationstest.
- K1 behoben: `pdh-feed.css` nur in `frame.gohtml`, nicht in `frame_shared.gohtml`; `TestFeedCSSOnlyInNewFrame`, Goldens grün.
- K2 behoben: Board öffnet den Lesebereich nur für Störung, Ticket, Aufgabe, Wartung mit echter Kennung; DOM-Test.
- K3 behoben: Wartungs-Maßnahme schreibt eine Verlaufszeile „Maßnahme ergänzt“.
- K4 behoben: Verlauf des Bausteins mit Grenze abgefragt statt `recordHistoryAll` bis 5000.

## Codex Runde 2
- Ruling Verlauf (Befund 2): Der Verlauf im Feed folgt derselben Regel wie die Detailseite (`queryHistory`), kein eigener Weg. Tests ergänzt (`TestLoadWorkFeedLinksViewAndConstruction`): Verknüpfung auf ein Projekt ohne Ansichtsrecht und auf einen Zielvorgang in Bau-Sperre erscheint nicht im Feed (Titel nicht im HTML/Eintrag), Gegenproben mit Recht bzw. vor dem Bau.
- Ruling htmx-Ablehnung (Befund 1): htmx-Fragmente antworten bei Ablehnung mit 200 und sichtbarer Meldung (htmx tauscht 4xx nicht aus). `TestWorkFeedSchlusskorrektur` prüft jetzt genau 200, Meldung „Archiviert“, kein Formular (`wa-feed-add`, `<textarea`), nichts geschrieben; ohne HX-Request 423.
- Befund 3 behoben: Nach einer Ablehnung unter der Zeilensperre (inzwischen archiviert/abgeschlossen) wird der Feed neu geladen (frischer Stand, kein Eingabeformular, Entwurf nicht zurückgegeben). Testhaken `feedBeforeLock` (nur Tests); `TestWorkFeedRefusalReloadsAfterLock` archiviert bzw. schließt zwischen Vorprüfung und Sperre (htmx: 200 ohne Formular; ohne htmx 423/409; nichts geschrieben).
- Befund 4 behoben: Englischer Fehlertest prüft den englischen Text „Please enter a report.“ (Sprache der Person und `i18nDir` im Test gesetzt; Cookie-Name ist `pdh_lang`, die Sprache der Person geht vor).
- Befund 5 behoben: `pdh-board.js` zählt die Mehrfachauswahl aus der ganzen Auswahl (auch nicht lesbare Karten); DOM-Test für die gemischte Auswahl (`board_reader_dom.js`).