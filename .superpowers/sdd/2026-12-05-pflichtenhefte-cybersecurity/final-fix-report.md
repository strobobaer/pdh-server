# Bericht Korrekturrunde (0.82.111)

F1-F9 umgesetzt; F10 nur als Text (Migration unverändert). Tests neu: internal/web/infra_obligation_fixes_test.go (Unit), infra_obligation_fixes_integration_test.go; angepasst: infra_obligations_test.go, infra_obligation_view_test.go, infra_obligation_files_test.go, infra_obligation_rights_integration_test.go.

## RED
Vorgehen: Quelldateien per git stash zurückgestellt, Tests plus Platzhalter für die neuen Symbole (altes Verhalten) behalten, Lauf `go test -tags integration ./internal/web -run 'ObligationFix|AcquireUploadSlot|TestReadObligationFormVersion'`; danach Platzhalter entfernt, Stash zurück. Ausgabe:
~~~
--- FAIL: TestObligationFixLogFileLocked (0.37s)
    infra_obligation_fixes_integration_test.go:56: Nachweis-Datei löschen am released: "", erwartet die Sperre
    infra_obligation_fixes_integration_test.go:59: released: Datei oder Zeile trotz Sperre weg (0 Zeilen, 0 Dateien)
    infra_obligation_fixes_integration_test.go:55: Status 404, erwartet 303: Eintrag nicht gefunden
--- FAIL: TestObligationFixDoneBrokenForm (0.25s)
    infra_obligation_fixes_integration_test.go:118: Meldung bei kaputtem Formular: ""
    infra_obligation_fixes_integration_test.go:121: Nachweis trotz kaputtem Formular: 1
    infra_obligation_fixes_integration_test.go:127: ohne Recht: Meldung "Keine Berechtigung für diesen Eintrag", 2 Lesezugriffe (erwartet Verweigerung ohne Lesen)
    infra_obligation_fixes_integration_test.go:130: Nachweis ohne Recht
    infra_obligation_fixes_integration_test.go:137: Nachweis des einfachen Formulars fehlt
--- FAIL: TestObligationFixNoSightNoRights (0.32s)
    infra_obligation_fixes_integration_test.go:171: pflichten: anlegen ohne Sicht erlaubt
    infra_obligation_fixes_integration_test.go:177: pflichten: erledigen ohne Sicht erlaubt
    infra_obligation_fixes_integration_test.go:180: pflichten: hochladen ohne Sicht erlaubt
    infra_obligation_fixes_integration_test.go:171: cyber: anlegen ohne Sicht erlaubt
    infra_obligation_fixes_integration_test.go:177: cyber: erledigen ohne Sicht erlaubt
    infra_obligation_fixes_integration_test.go:180: cyber: hochladen ohne Sicht erlaubt
    infra_obligation_fixes_integration_test.go:183: cyber: Datei löschen ohne Sicht erlaubt
    infra_obligation_fixes_integration_test.go:187: Zeilen verändert: 2 -> 4
    infra_obligation_fixes_integration_test.go:190: Nachweis ohne Sicht: 2
    infra_obligation_fixes_integration_test.go:193: Anhänge verändert
--- FAIL: TestObligationFixCyberKindSwitch (0.22s)
    infra_obligation_fixes_integration_test.go:230: Nachweis: Meldung ""
    infra_obligation_fixes_integration_test.go:233: Nachweis: Art geändert auf inspection
    infra_obligation_fixes_integration_test.go:230: Datei: Meldung ""
    infra_obligation_fixes_integration_test.go:233: Datei: Art geändert auf inspection
    infra_obligation_fixes_integration_test.go:230: Datei am Nachweis: Meldung ""
    infra_obligation_fixes_integration_test.go:233: Datei am Nachweis: Art geändert auf inspection
--- FAIL: TestObligationFixDiscardAttachments (0.15s)
    infra_obligation_fixes_integration_test.go:267: Anhang-Zeile nach dem Zurücknehmen mit abgebrochenem Kontext noch da
--- FAIL: TestObligationFixDownloadKindInQuery (0.15s)
    infra_obligation_fixes_integration_test.go:289: Art zwischen Prüfung und Abfrage gewechselt: Datei trotzdem geliefert
    infra_obligation_fixes_integration_test.go:292: andere Anlage: Datei geliefert
--- FAIL: TestObligationFixNewVersionNeedsRelease (0.21s)
    infra_obligation_fixes_integration_test.go:319: nur obligations, alte Fassung abgenommen: ""
    infra_obligation_fixes_integration_test.go:322: nach Ablehnung: Status "superseded", 2 Zeilen
    infra_obligation_fixes_integration_test.go:326: nur obligations, alte Fassung freigegeben: ""
    infra_obligation_fixes_integration_test.go:335: mit edit: "Diese Fassung wurde ersetzt und lässt sich nicht mehr ändern"
--- FAIL: TestObligationFixNonSpecClearsFields (0.13s)
    infra_obligation_fixes_integration_test.go:360: anlegen: "Ungültiger Lieferant"
--- FAIL: TestObligationFixCalendarLayerRule (0.14s)
    infra_obligation_fixes_integration_test.go:381: nur infrastructure.edit: Ebene fehlt
--- FAIL: TestAcquireUploadSlot (0.02s)
    infra_obligation_fixes_test.go:26: bei vollen Plätzen: <nil>, erwartet errObligationUploadBusy
    infra_obligation_fixes_test.go:56: abgebrochener Kontext: <nil>, belegt 0
--- FAIL: TestObligationFixTemplates (0.24s)
    infra_obligation_fixes_test.go:79: released: ohne Freigabe-Recht wird „Neue Fassung“ angeboten
    infra_obligation_fixes_test.go:79: accepted: ohne Freigabe-Recht wird „Neue Fassung“ angeboten
    infra_obligation_fixes_test.go:104: ersetzte Fassung zeigt Fälligkeit oder Warnsymbol
    infra_obligation_fixes_test.go:117: Überschrift des Überblicks
--- FAIL: TestReadObligationFormVersion (0.00s)
    infra_obligations_test.go:150: Prüfpflicht: {kind:inspection title:T basis: inspector: notes: interval:12 remind:30 responsible: lastDone:<nil> nextDue:<nil> version:1.2 partnerID:0191a2b3-c4d5-7e6f-8a9b-0c1d2e3f4a5b details:map[]} <nil>
FAIL
FAIL	pdh/internal/web	2.422s
FAIL

~~~

## Je Punkt (GREEN = Abschlusslauf unten)
- F1: infra_obligation_files.go InfraObligationFileDeleteWeb nutzt obligationLockErr auch für Nachweis-Dateien; obligationLogFileLockErr entfernt. Test TestObligationFixLogFileLocked.
- F2: infra_obligations.go InfraObligationDoneWeb: erst obligationAccess, dann MaxBytesReader + ParseMultipartForm, Fehler außer ErrNotMultipart -> errObligationFileUnreadable vor jedem Schreiben. Test TestObligationFixDoneBrokenForm (zählender Körper, 0 Lesezugriffe ohne Recht).
- F3: infra_obligation_rights.go obligationRightsFn: ohne canViewInfra alles verweigert (auch Anlegen, läuft ebenfalls darüber). Test TestObligationFixNoSightNoRights.
- F4: InfraObligationSaveWeb: Update in Transaktion mit FOR UPDATE, Prüfung auf Nachweis/Anhang (Eintrag und Nachweise), UPDATE in derselben Transaktion; errObligationCyberEvidence, Übersetzungen en/ro/tr/mk, Handbuchsätze. TestObligationFixCyberKindSwitch. TestObligationCyberNotInInfraHistory musste umgestellt werden (Art-Wechsel vor dem Erledigen).
- F5: discardObligationAttachments mit context.WithoutCancel, Datei nur nach erfolgreichem Löschen der Zeile. TestObligationFixDiscardAttachments (abgebrochener Kontext). Der Fall "Löschen scheitert" ist nicht einzeln getestet (Datenbankfehler schwer zu erzeugen).
- F6: acquireUploadSlot / obligationUploadSlots (Größe 4) vor Begin in FileUploadWeb und (nur mit Datei) DoneWeb. Pool: MaxConns 25 (pkg/database/database.go:22), je Upload 2 Verbindungen, also höchstens 8, mindestens 17 frei. TestAcquireUploadSlot.
- F7: obligationFileRow mit Join auf infra_obligations (Anlage und Art). TestObligationFixDownloadKindInQuery (direkt gegen die Funktion).
- F8: InfraObligationNewVersionWeb: released/accepted brauchen Rights.Release, draft Edit; next_due wird übernommen; Taste nur bei erlaubtem Fall (canVer in infra_detail.gohtml). TestObligationFixNewVersionNeedsRelease, TestObligationFixTemplates.
- F9: readObligationForm leert version/partner_id außer bei Pflichtenheft (Status kam nie aus dem Formular); gateRules-Eintrag für .../obligations/{oid}/delete (infrastructure.admin); Überschrift "Fällige Prüfungen & Nachweise"; ersetzte Fassung ohne "fällig"/Warnsymbol; calendarObligationLayer (view|edit|obligations); Handbuch "(nicht Cybersecurity)". Tests TestObligationFixNonSpecClearsFields, TestObligationFixCalendarLayerRule, TestObligationFixTemplates, TestReadObligationFormVersion.
  Hinweis Gate: Die Sperre greift vor dem Handler, ein Löschen ohne infrastructure.admin liefert 403 statt "nicht gefunden" (verrät nur, dass die Route Admin braucht, nicht ob der Eintrag existiert). Gate-Test grün.

## F10
Die erste Fassung (nur infrastructure.edit + admin) hatte ich schon uncommittet umgesetzt: Migration 254 geändert, checksums neu, Test angepasst, pdh_test_proj2 angelegt (Ergebnis dort: admin, asset_manager, manager), 2 Zeilen in pdh_test_proj gelöscht. Nach der Berichtigung zurückgenommen (nichts committet, kein Revert-Commit nötig):
- git checkout -- migrations/254_infra_obligation_kinds.up.sql migrations/checksums.txt internal/web/obligation_kinds_integration_test.go; git diff b335410c --stat -- migrations/ leer; TestMigrationsFrozen grün.
- DROP DATABASE pdh_test_proj2 (nur diese).
- pdh_test_proj: beide INSERTs der Migration 254 (infrastructure.edit, it.edit; ON CONFLICT) erneut ausgeführt: INSERT 0 3 und INSERT 0 5.
- Rollen mit infrastructure.cyber in pdh_test_proj am Ende: admin, asset_manager, manager, technician, worker (alle ohne Abteilung).
- Handbuch (Rechte-Liste) und CHANGELOG (Neu) sagen, wer das Recht beim Update bekommt, mit Hinweis auf Rollen & Rechte. Entwurf und Plan nicht angefasst.

## Abschlussläufe
go build ./..., go vet ./internal/web, go vet -tags integration ./internal/web ohne Meldung. Dann (run.sh), Muster Obligation|AcquireUploadSlot|Help|I18n|Gate|Icons|ColorLiterals|Calendar|Attachment|Uploads|Changelog|ClassicWork:
~~~
--- ohne integration
ok  	pdh/internal/web	8.085s
--- mit integration
ok  	pdh/internal/web	17.318s
--- frozen
ok  	pdh/pkg/database	0.965s

~~~
Kein voller Lauf; keine bekannt wackligen Tests aufgefallen.

## Commits
~~~
94740499 Handbuch, Änderungsprotokoll, Übersetzungen: Korrekturrunde Prüfungen & Nachweise, Vergabe des Rechts (0.82.111)
9b2ffed8 Korrekturrunde Prüfungen & Nachweise: Dateisperre, Formular, Sicht, Art-Wechsel, Uploads, neue Fassung (0.82.111)
~~~
# Runde 2 (Ausgangsstand 94740499, Commit 44279372)

## G1 – keine zweite Verbindung unter Zeilensperre
- infra_obligation_files.go InfraObligationFileUploadWeb: Vorprüfung ohne Sperre (Status lesen, obligationLockErr), dann Upload OHNE Transaktion, danach `obligationLockCheck` (kurze Transaktion, FOR SHARE, am Ende ausdrücklich zurückgerollt); bei Ablehnung `discardObligationAttachments` und Meldung. Rest-Fenster (bewusst so vorgegeben): zwischen Prüfung und Ende kann eine gleichzeitige Freigabe passieren.
- infra_obligations.go InfraObligationDoneWeb: Kennung des Nachweises vorab (`SELECT pdh_uuid_v7()::text`), Datei vor der Transaktion mit refObligationLog und dieser Kennung, Transaktion (FOR UPDATE, superseded abweisen, INSERT mit `COALESCE(NULLIF($6,'')::uuid, pdh_uuid_v7())`, UPDATE, Commit), danach ausdrücklich `tx.Rollback` und erst dann `discardObligationAttachments` bei Fehler. Ohne Datei entsteht die Kennung weiter in der Anweisung.
- discardObligationAttachments: eigene Frist `WithTimeout(WithoutCancel(ctx), 15s)`.
- Begrenzung (obligationUploadSlots, acquireUploadSlot, errObligationUploadBusy, TestAcquireUploadSlot) entfernt. Die zwei angehängten Übersetzungen der Busy-Meldung stehen noch in den Katalogen (TestI18nCatalogsComplete grün).
- Durchsicht der übrigen Handler (Aufrufe über den Pool bei offener Transaktion):
  - InfraObligationSaveWeb: nur tx im Fenster; bei 0 Zeilen/„nicht gefunden“ vor `obligationLockedErr` (liest über h.db) ausdrücklich zurückgerollt; Verlauf erst nach Commit. In Ordnung.
  - InfraObligationStatusWeb: nur tx; Verlauf nach Commit. In Ordnung.
  - InfraObligationNewVersionWeb: nur tx; Verlauf nach Commit. In Ordnung.
  - InfraObligationDeleteWeb: nur tx; Dateien entfernen und Verlauf nach Commit. In Ordnung.
  - InfraObligationFileDeleteWeb: nur tx; Dateien und Verlauf nach Commit; Fehlerzweige ohne Pool-Aufruf. In Ordnung.
- Tests (Datei infra_obligation_fixes_integration_test.go): TestObligationFixUploadChecksAfterSave ((a) freigegeben, (b) Erledigen mit Datei am ersetzten, (c) Nachweis und Datei, Anhang am Nachweis, UUIDv7), TestObligationFixNoSecondConnectionUnderLock ((d) Pool mit MaxConns=1, 10 s Frist).
- RED ((d) mit dem alten Ablauf; die Tests (a)–(c) und G4 sind auch am alten Stand grün, weil das Ergebnis dort dasselbe war – der Test sichert das neue Verhalten; Stand der Quelle vor G1/G2/G3 per git stash; G2/G3-Tests dafür kurz ausgeblendet, da sie neue Symbole brauchen):
~~~
--- FAIL: TestObligationFixNoSecondConnectionUnderLock (20.15s)
    infra_obligation_fixes_integration_test.go:515: Upload mit einer Verbindung: "Die Datei wurde nicht gespeichert – erlaubt sind Bilder, PDF, Office-Dateien, Text und CSV bis 20 MB"
    infra_obligation_fixes_integration_test.go:518: Erledigen mit Datei mit einer Verbindung: "Das hat nicht geklappt. Bitte noch einmal versuchen."
    infra_obligation_fixes_integration_test.go:521: Datei am Eintrag fehlt
    infra_obligation_fixes_integration_test.go:523: no rows in result set
FAIL
FAIL	pdh/internal/web	20.905s
FAIL

~~~

## G2 – einfaches Formular streng
infra_obligations.go InfraObligationDoneWeb: nach Inhaltstyp getrennt (multipart -> ParseMultipartForm, sonst ParseForm); neue Meldung errObligationFormUnreadable (infra_obligation_files.go) ""Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen."". Test TestObligationFixDoneBrokenSimpleForm. RED nur als Compilefehler (Symbol errObligationFormUnreadable fehlt am alten Stand). Übersetzung der neuen Meldung in den Katalogen: nicht ergänzt (siehe Bedenken).

## G3 – Art in den Folgeabfragen
infra_obligations.go loadObligationLogs und infra_obligation_files.go loadObligationFiles verbinden mit infra_obligations und verlangen `o.kind <> 'cybersecurity' OR cyberOK`; infra_obligation_view.go obligationKindsOf übergibt das Cyber-Recht der Person. Nur der Reiter der Anlage lädt Nachweise/Dateinamen von Einträgen (Überblick, Kalender, Planer, Schnellübersicht zeigen nur Titel, Anlage, Fälligkeit). Test TestObligationFixFollowUpQueriesCheckKind (RED als Compilefehler, neue Signatur).

## G4
- TestObligationFixDeleteGateUsesInfraID: Gate-Middleware, infrastructure.admin nur in Abteilung A: Löschen an Anlage A durchgelassen, an B nicht. (Regel war schon richtig, Test sichert es.)
- CHANGELOG: Satz zur Rechtevergabe von Neu nach Sicherheit verschoben.
- Handbuch: Satz zur Sperre der Nachweis-Dateien vor den Zurück-auf-Entwurf-Satz.
- Abzeichen ersetzter Fassung: ShowState blendet es schon aus; TestObligationFixTemplates prüft jetzt auch, dass im Block „Frühere Fassungen“ weder „überfällig“ noch b-red steht.

## Abschlussläufe
go build ./..., go vet ./internal/web, go vet -tags integration ./internal/web:
~~~
VET-OK
--- ohne integration
ok  	pdh/internal/web	8.968s
--- mit integration
ok  	pdh/internal/web	20.040s

~~~
Muster: Obligation|Help|I18n|Gate|Icons|ColorLiterals|Calendar|Attachment|Uploads|Changelog|ClassicWork (Datenbank pdh_test_proj).
## Runde 3 (Commit 33a47a83, Ausgang 44279372)

**Stellen mit Datenbankzugriff im Anhangs-Dienst** (`internal/modules/attachments/attachments.go`): `r.db.QueryRow` (Save, List, Delete, SetRecordImage u. a.), `r.db.Query` (List), `r.db.Exec` (Delete, SetRecordImage), `s.repo.db.Exec` (Verlaufszeilen in `Upload` und `SetRecordImage`) - nur Exec/Query/QueryRow, keine Abweichung.

- **H1** attachments.go: Schnittstelle `DB` (Exec/Query/QueryRow, pgx v5), `Repository.db` ist `DB`, neu `NewRepositoryTx(tx pgx.Tx)`, `NewRepository(*pgxpool.Pool)` unverändert. Zusatz: scheitert `Save`, wird die eben geschriebene Datei entfernt (vorher verwaist). Test `TestObligationFixAttachmentsViaTx`: Rollback nimmt Zeile und Verlaufszeile mit, Commit macht beide sichtbar.
- **H2** infra_obligation_files.go `InfraObligationFileUploadWeb`: Begin, Status `FOR SHARE` (mit Art/Anlage), `obligationLockErr`, `Upload` über `NewRepositoryTx`, Commit. Bei Fehler Rollback, danach `removeObligationFiles`. Verlaufszeile der Anlage (Nicht-Cyber) weiter nach dem Commit. Nichts über `h.db` unter der Transaktion.
- **H3** infra_obligations.go `InfraObligationDoneWeb`: wieder eine Transaktion; Nachweis-Kennung wieder in der Anweisung (keine Vorab-Kennung); Upload in Sicherungspunkt (`obligationLogUpload` in infra_obligation_files.go, `tx.Begin`); scheitert nur die Datei: Sicherungspunkt zurück, Datei weg, Nachweis bleibt, Meldung wie bisher; scheitert die äußere Transaktion: Dateien nach dem Rollback entfernt.
- **H4** `discardObligationAttachments`, `obligationLockCheck` und `TestObligationFixDiscardAttachments` entfernt.
- **H5** Tests (alle in infra_obligation_fixes_integration_test.go): `TestObligationFixUploadWaitsForKindSwitch` (a), `TestObligationFixUploadWaitsForRelease` (b), `TestObligationFixDoneFileDBFailure` (d, Auslöser auf `attachments` für `boom.pdf`), `TestObligationFixUploadChecksAfterSave` umbenannt in `...UploadRejectedLeavesNothing`, `TestObligationFixNoSecondConnectionUnderLock` unverändert grün (Pool mit einer Verbindung, beide Wege).
  - RED (red3.txt, gegen unveränderten Code): (a) „während des Wartens sichtbar: 1 Zeilen, 1 Dateien“ und „nach der Ablehnung: 0 Zeilen, 0 Dateien, 1 Verlaufszeilen“; (b) dasselbe; (d) „nach dem Fehler: 0 Zeilen, 1 Dateien“ (verwaiste Datei).
  - GREEN: alle drei grün, `-run 'ObligationFix|ObligationFiles'` komplett grün.
- **H6** CHANGELOG-Tippfehler berichtigt; `errObligationFormUnreadable` in en/ro/tr/mk angehängt; die zwei unbenutzten Einträge „Gerade werden andere Dateien gespeichert…“ (aus Runde 1) ersetzt/entfernt.
- **H7** Kommentare (Kopf des Uploads, `InfraObligationSaveWeb`) angepasst; abgelehnte Uploads prüfen jetzt auch `record_history` (keine Zeile).
- Abschluss: `go build ./...`, `go vet ./internal/web ./internal/modules/attachments`, `go vet -tags integration ./internal/web` grün; gezielter Lauf mit und ohne `-tags integration` grün (final-runs3.txt); `go test ./internal/modules/attachments/...`: keine Testdateien.

**Abweichung/Grenzen:** Die Gegenrichtung von H5 (a) (Art-Wechsel wartet auf einen laufenden Upload) ist nicht als eigener Test gebaut; sie ergibt sich aus derselben Sperre (FOR SHARE gegen FOR UPDATE) und wird durch `TestObligationFixCyberKindSwitch` (Wechsel mit Datei abgelehnt) abgedeckt.

## Runde 4 (Ausgang 33a47a83)

- **J1** attachments.go: `Repository.inTx` (gesetzt von `NewRepositoryTx`); `Upload` gibt in einer Transaktion Fehler des Verlaufs-INSERT und von `Save` samt den schon gespeicherten Anhängen zurück (Pool-Aufrufer unverändert, nur Warnung). `obligationLogUpload` (infra_obligation_files.go): bei jedem Dienstfehler sofort `sp.Rollback`, nie `sp.Commit`; scheitert `sp.Commit` oder `sp.Rollback`, ist die Anfrage ein Fehler (äußeres Rollback, Dateien entfernt, `plainErr`). Upload am Eintrag: derselbe Fehler führt zu Rollback und Dateien weg (bestätigt). Tests: `TestObligationFixDoneFileHistoryFailure` (Verlauf scheitert; zweite Datei scheitert; Verlauf der zweiten scheitert – Nachweis und Fälligkeit bleiben, keine Anhangs-/Verlaufszeile, keine Datei), `TestObligationFixUploadHistoryFailure`. RED (red4.txt, mit `inTx=false` als altem Verhalten): „Meldung 'Das hat nicht geklappt…'“ und „no rows in result set“ (Nachweis verloren); GREEN danach. (b) war auch vorher schon richtig (Commit-Fehler → Rollback), dient als Absicherung.
- **J2** `obligationCommit` (Commit mit `WithoutCancel`, 30 s) und `removeObligationFilesAfterCommitErr(ctx, oid, atts)`: nach Commit-Fehler nur Dateien entfernen, deren Anhangszeile sicher fehlt (je Kennung EXISTS über den Pool, 5 s, entkoppelt); Zeile da oder Abfrage scheitert → Datei bleibt; Warnung im Protokoll mit Eintrag und Zahlen, ohne Dateinamen. In beiden Handlern. Test `TestObligationFixRemoveFilesAfterCommitErr` (a Zeile da → Datei bleibt, b Zeile fehlt → weg, c geschlossener Pool → bleibt) grün.
- **J3** `TestObligationFixAttachmentsViaTx` räumt die Dateien auf. Frage AfterSave: `attachments.AfterSave` (attachments.go, `go AfterSave(a, absPath)` vor dem Commit) ist `h.fileAttachmentToDrive` (drives.go:373/492); `copyAttachment` ruft `documentFolder` (drives.go:437), das bei `driveModuleFolders[refType]` ohne Eintrag (obligation/obligation_log fehlen) sofort `false` liefert, bevor `recordTitle` die Datenbank anfasst; ohne Dokumentenwurzel endet es schon in Zeile 494. Also kein Datenbankzugriff, keine Änderung nötig.
- Läufe: `go build ./...`, `go vet ./internal/...`, `go vet -tags integration ./internal/web`, gezielt `Obligation|Help|I18n|Gate|Icons|ColorLiterals|Calendar|Attachment|Uploads|Changelog|ClassicWork` mit und ohne `-tags integration` grün (final-runs4.txt).


## Runde 5

**K1**: `removeObligationFilesAfterCommitErr(ctx, xid, atts)` entscheidet jetzt über `pg_xact_status($1::xid8)` (Pool, 5 s, entkoppelt). Nur bei `aborted` werden die Dateien entfernt; `committed`, `in progress`, NULL und Abfragefehler lassen sie liegen. Die `SELECT EXISTS`-Prüfung ist entfallen. Neue Hilfsfunktion `obligationXID` (`SELECT pg_current_xact_id()::text`) wird in `InfraObligationFileUploadWeb` und `InfraObligationDoneWeb` direkt nach dem Beginn der Transaktion gelesen (Fehler: normaler Fehler vor dem Commit, `plainErr`). Protokoll: Warnung mit Transaktion, Status, Zahl der Dateien, ob entfernt (keine Dateinamen). `pg_xact_status` braucht PostgreSQL 13; das Labor (54330) liefert es, die Version in `deploy/` wurde nicht eigens geprüft (Compose-Suche ohne Treffer).
**RED**: Vorab ein Test mit offener Transaktion gegen den alten Stand: `(c) offene Transaktion, Datei trotzdem entfernt` – FAIL (Lauf: `go test -tags integration ./internal/web -run TestObligationFixRedOpenTx -count=1 -v`). Danach durch den Umbau ersetzt.
**GREEN**: `TestObligationFixRemoveFilesAfterCommitErr` mit (a) festgeschrieben bleibt, (b) zurückgerollt weg, (c) offen bleibt, (d) geschlossener Pool bleibt – PASS.
**K2**: `obligationLogUpload` gibt den Fehler von `tx.Begin` direkt zurück (`false, nil, err`); Importreihenfolge in `infra_obligations.go` berichtigt; Testdatei `zweifel.pdf`. gofmt (auf LF-Inhalt) leer.
**Läufe**: `go build ./...`, `go vet ./internal/...`, `go vet -tags integration ./internal/web` ohne Meldung; `go test -tags integration ./internal/web -run TestObligation -count=1 -v` alle PASS (u. a. alle `TestObligationFix…`); ohne Tag `-run TestObligation` ok.