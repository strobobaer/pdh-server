# Checkliste: offene und teilweise umgesetzte Punkte (Stand 14.12.2026, 0.82.173)

Grundlage: Entwurf 0.90.0 (`docs/superpowers/specs/2026-11-25-einheitliche-oberflaeche-design.md`,
Abschnitte 5–13), `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`, Liste „Offene
Punkte“ in `AGENTS.md` (Punkte 1–88), `CHANGELOG.md` und der Code von `main`.
Zeichen: `[ ]` offen · `[~]` teilweise umgesetzt (was fehlt, steht dahinter) ·
`[x]` erledigt (auf `main`, meist auch auf dem Testverbund).
Am 14.12.2026 am Code abgeglichen sind die Abschnitte **A, B, D, E, F** (alles zu 0.90.0) und der neue
**Paketschnitt 0.90.0** am Ende. Die Abschnitte C und G–N sind **nicht neu geprüft** (Stand 05.12.2026).
„(nur im Browser prüfbar)“ heißt: am Code nicht zu entscheiden, Stand unverändert übernommen.
„Produktiv-Testserver“ ist die produktive Testversion; Einspielen dort nur durch den Anwender, mit Sicherung.

Ziel des Anwenders (30.11.2026): **ein funktionierendes System, das im neuen
Design glänzt; eine Grundeinstellung, die mit Widgets angepasst werden kann;
Symbolleisten mit Schnellstart-Funktionen, die für jeden Bereich eigens
ausgewählt werden können.**

Bestätigte Reihenfolge (14.12.2026, Tempo gewünscht): 1 übrige Bereiche im neuen Aufbau · 2 Widgets ·
3 Rastermodus · 4 gleiche Bausteine · 5 Stammdaten zusammenführen · 6 Kleinbefunde Optik · 7 Abschluss.
Dazu gehört der Rest der Betriebsmittel (Fuhrpark), siehe Paketschnitt.

## Ergebnisse zum Ziel (Stand 14.12.2026)

| Teilziel | Stand | Erreicht mit / offen |
|---|---|---|
| Schnellstart-Symbolleisten je Bereich | **erledigt** | 0.82.83, 0.82.84, 0.82.86 |
| Grundeinstellung mit Widgets | **teilweise** | Raster, Startseite je Rolle, Cockpit aus Widgets (`cockpit.go`); offen: Leitstand im Raster, Übersichtsseiten je Bereich, Widgets der Bereiche, Rastermodus für Baum und Detail |
| Funktionierendes System im neuen Design | **teilweise** | Baum und Detail für Vorgänge, Stillstände, KVP, Projekte, Material, Infrastruktur, Labor, Messmittel, Verwaltung; offen: Planung, Anlagen-Rest, Wissen, Daten, Beschaffung/Bestellungen, Bausteine, Kleinbefunde, 0.90.0 |
| KI-Zugang (Zusatzauftrag) | **teilweise** (Stand 05.12.) | siehe D und I |
| Abgleich mit dem Fremdsystem | **erledigt, Abnahme offen** (Stand 05.12.) | siehe G |

## A. Neues Design (0.90.0)

### A1 Gestaltungsgrundlage (Teil 1, 0.82.62)
- [~] Feste Farbwerte auf 0 – noch 1006 in rund 96 Dateien (`internal/web/testdata/color_literals.txt`;
  am meisten `pdh.css`, `global_dashboard`, `terminal`, `easy`); der Wächter lässt nur sinken.
  Ausnahmen: E-Mails, Druck, Handbuch-Skizzen.
- [~] Bausteinkatalog – Seite „Gestaltung“ da; im Design System des Anwenders in Claude (von hier nicht prüfbar).
- [ ] Messung 4× gedrosselt mit `deploy/lab/seitenaufbau/messung.js` nach Teil 1/2 (keine Messnotiz seit
  `notes/2026-11-24-seitenaufbau-abnahme.md`).
- [ ] Kleinpunkte: `pdh-boot` ohne try/catch (`widgets/frame_shared.gohtml`), Farbwächter zählt
  `web/static/ui/*.js` nicht und nimmt `widgets/kvp.gohtml` ganz aus (`design_guard_test.go`); Cache-Schlüssel
  nur Version.

### A2 Rahmen (Teil 2/2b, 0.82.65/0.82.68)
- [~] Statusleiste: Meldungen, Update-Stand, Grund einer Ablehnung da. Offen: am Handy ohne Text
  (`pdh.css` blendet `.footer-status-left`/`.footer-status-error` aus), „Update läuft“ schon in der
  Nachfrage-Phase (`pdh-frame.js`, Ereignis `pdh:maint`), gleiche Meldungen nicht zusammengefasst
  (`logAdd`). Doppelte Warnung mit grünem Balken im neuen Rahmen (0.82.110 nur klassisch behoben, nur im
  Browser prüfbar).
- [x] Untere Leiste am Handy (4 Bereiche + „Mehr“ + Benutzer).
- [x] Dropdown „Geöffnet“ im Band Start (0.82.88).
- [~] Strg+K (`palette.go`): Aktionen, Seiten, Anlagen, Einstellungen, Störungen, Tickets, Aufgaben, Wartung,
  Projekte, KVP, Ersatzteile, Labor, Messmittel. Offen: Rüstzeiten, Stillstände, IT-Assets, Dokumente,
  Personen, Bestellungen; „Lädt …“ und Zeitlimit (`pdh-frame.js`).
- [~] Rückgängig/Verwerfen (11.12): Dashboard und Einstellungen (`pdh-edit.js`, `pdh-settings.js`), eigener
  Rückgängig-Hinweis beim Ziehen im Baum; offen: Listen, Detail, Zuordnungen.
- [~] PDH als App (11.11): Knopf da; Abnahme über HTTPS am Produktiv-Testserver offen.
- [x] Leitstand: Gäste sehen in der neuen Oberfläche nur noch einen Anmelde-Knopf (0.82.149).
- [ ] Ecke „Anmelden“ am Leitstand deckt am Rand die Legende des Zeitstrahls (nur im Browser prüfbar).
- [ ] Kleinbefunde Optik: „Verwaltung“ in der Leiste gekürzt und Benutzername auf 56 px gekürzt
  (`frame.css`, `.ft-uname`), Neu-anlegen-Assistent nach „Neu“ nicht per Esc schließbar
  (`widgets/create_wizard.gohtml`, Tastatur nur am Fenster), feste Ecken/Abstände in `frame.css`; nur im
  Browser prüfbar: Schatten der rechten Leiste bis 1024 px, Seite „Messstellen“ läuft bei 1024 px über,
  Karte „Details“ an Ticket/Rüstzeit ragt bei 768 px hinaus.
- [x] Version und Logo im neuen Rahmen (`widgets/frame_new.gohtml`, `frame.gohtml`).
- [~] Einstellungen je Bereich (11.3): `ribbon.go` `areaSettings` hat nur Start und Verwaltung.

### A3 Seitenvorlagen und Zuordnen (12, 13.2)
- [x] Jede Seite genau eine Vorlage (0.82.95, `page_templates.go`, Wächter
  `TestEveryPageExactlyOneTemplate`, Seite Verwaltung → Seitenaufbau).
- [x] Zuordnen durch die Firma (0.82.75, `nav_assignment.go`).
- [x] Hinweis auf die Vorlage am Seitentitel mit „wer zuletzt wann“ (11.10; `page_templates.go`
  `templateTipFor`, `widgets/frame_new.gohtml`).
- [~] Seiten nach ihrer Vorlage umgebaut: Cockpit (Dashboard, Leitstand), Baum und Detail (Vorgänge,
  Stillstände, KVP, Projekte, Material, Infrastruktur, Labor, Messmittel, Benutzer/Rollen/Einstellungen),
  Liste (Lagerbewegungen, Zeitbuchungen), Aktion (Buchen, Umbuchen, Inventur). Offen: Planung, Anlagen-Rest,
  Wissen, Daten, Beschaffung/Bestellungen, Rastermodus – siehe E.

### A4 Vorgänge als Liste und Detail (Teil 3 / 13.3)
- [x] Vorgänge im Baum, Liste als Standard, Detail in der Mitte, Kurzdetail; Lesebereich in drei Spalten
  (0.82.98, 0.82.99, 0.82.130/139).
- [x] Aktionen im Menüband, Standardgruppe „Bearbeiten“ (0.82.146, `ribbon_std.go`), Leiste am Handy.
- [x] Filter mit Anzahl (Alle offenen, Meine, ohne Zuständigen, je Status, überfällig, erledigt, Archiv) als
  Auswahl über dem Baum (`work_board.go`, `widgets/work_tree.gohtml`).
- [~] Detail nach 5.3: Reiter liegen im Band (`work_ribbon.go`), Kurzansicht da; die Reiter-Auswahl unter dem
  Detailkopf (Baum-Entwurf 4) fehlt, die Detailseiten selbst sind nur teilweise umgebaut.
- [~] Dieselbe Liste für weitere Seiten: Lagerbewegungen, Zeitbuchungen, Ersatzteile, Lager, Benutzer
  erledigt; offen: IT-Assets, Bestellungen, Beschaffung.
- [x] Papierkorb am Ticket ohne Route – entfernt (0.82.149). Löschen für Störung/Aufgabe gibt es im Web
  weiterhin nicht (kein Auftrag).

### A5 Übrige Bereiche (Teil 6)
- [ ] Planung, Anlagen-Rest, Wissen, Daten, Beschaffung/Bestellungen/Hersteller – siehe E und Paketschnitt.
- [~] Auswahlfelder direkt erweitern („+“): Auswahlwerte der Feldsätze (0.82.132), Hersteller/Lieferant
  (0.82.133; `widgets/select_add.gohtml`, `pdh-select-add.js`); offen: Kategorien, Kostenstellen und weitere.
- [ ] Stammdaten zusammenführen (`notes/2026-11-24-stammdaten-bestandsaufnahme.md`): Partner und
  Kostenstellen sind je eine Tabelle; doppelt bleiben Freitextfelder (`spare_parts.manufacturer` wird neben
  `manufacturer_id` weiter geschrieben, `internal/modules/inventory/inventory.go`), Kategorien und Einheiten
  als Text, verstreute Wertelisten; eine zentrale Wertelisten-Tabelle gibt es nicht.

### A6 Dienste im Mittelrahmen (Teil 5)
- [~] Dienste mit Rechten, je Dienst ein Band (0.82.90, 0.82.145, `services.go`); offen: `frame-src` erst mit
  einer Content-Security-Policy (AGENTS.md Punkt 13).

### A7 0.90.0 (Teil 7)
- [ ] Neuer Rahmen für alle (Vorgabe im Code ist noch „klassisch“, `ui_frame.go`), Schalter und klassischer
  Rahmen (`base.gohtml`) entfallen, Handbuch vollständig, Abnahme im Browser (Fiori/Fluent × hell/dunkel ×
  320–1366 px, 120–160 %).

## B. Grundeinstellung mit Widgets (5.4, 13.1)
- [~] Raster mit zwölf Spalten, Tauschen, Größe, Tastatur – Dashboard und Cockpit (`widget_board.go`,
  `widget_grid.go`, `cockpit.go`); andere Seiten nicht.
- [x] Vorgabe je Rolle (`dashboard_roles.go`) und mitgelieferte Vorschläge.
- [x] Schnellstart-Kacheln je Rolle auf der Startseite (Widget „Schnellstart“).
- [ ] Leitstand auf demselben Raster (13.1; heute eigene Blöcke mit Größe, `leitstand_boards.go`).
- [ ] Übersichtsseiten je Bereich mit Widgets (13.1) – es gibt nur Startseite und Cockpit.
- [~] Widgets der Bereiche im Katalog (`dashboard_widgets.go`): Tickets, Störungen, Wartung, Aufgaben, Lager,
  KVP, Stunden, Listen, Messmittel, Schicht, Kalender, Dokumente, Notiz; offen: Stillstände, Rüstzeiten,
  Projekte, Labor, Betriebsmittel/Fristen, IT, Bestellungen.
- [x] Grenze 40 Widgets je Seite, jede Kachel lädt unabhängig (`dashboard_widgets.go` `maxWidgets`,
  `GET …/w/{id}`).
- [ ] Startseite: ein Widget zeichnet ein SVG mit negativer Breite (nur im Browser prüfbar).

## C. Fachliche offene Punkte (aus `AGENTS.md`)
- [ ] Produktiv-Testserver auf den aktuellen Stand bringen (Anwender, mit Sicherung). Vorher prüfen:
  Systembenutzer mit Karte (0.82.112: Karte meldet sie nicht mehr an), Fremdprogramme an der
  Lager-Schnittstelle (0.82.106: braucht ein Lager-Recht), Rollen mit Lagerrechten nur in einer Abteilung
  (0.82.100), Kommentartabelle und „Schreiben erlaubt“ am Abgleich-Profil (0.82.101), Vorgabewert
  „Stillstand Geplant“ im Profil (0.82.104).
- [ ] Abgleich: echte Spaltennamen der Fremdtabellen (Anwender), Fragen A/B des Entwurfs,
  Quelle aus mehreren Tabellen (JOIN/Sicht) – Stand 02.12., nicht nachgeprüft. Weiteres siehe G.
- [ ] Bäume per Ziehen Teil B: IT-Netzplan mit Uplink (Punkt 34) – Stand 02.12., nicht nachgeprüft.
- [ ] Betriebssystem-Updates Teil B: Verbund (Punkt 26) – Stand 02.12., nicht nachgeprüft.
- [ ] Copilot schlägt Fassungen der Messstellen vor (Punkt 24 „Danach“ 1) – Stand 02.12., nicht nachgeprüft.
- [ ] ESPPDH Teil 2 (Sensorkatalog), Teil 3 (Plausibilität), Vorlagen für Messaufgaben (16, 17) – Stand 02.12., nicht nachgeprüft.
- [ ] PDH-App Paket 3 Teil A (App) und weitere Pakete (22) – Stand 02.12., nicht nachgeprüft.
- [ ] Firmenstammdaten Paket B: Bestellung als PDF (19) – Stand 02.12., nicht nachgeprüft.
- [ ] Abnahmen an echter Hardware/Systemen (11, 21, 24): UniFi/Omada, SNMP, PLCSIM, ESPPDH, SFTP,
  Copilot mit Anthropic-Schlüssel – Stand 02.12., nicht nachgeprüft.
- [ ] Sicherheit, Bestand (Stand 0.82.107/0.82.110): Lesewege `GET /api/v1/maintenance/{checklists,plans,tasks}`,
  `/api/v1/attachments/{art}/{id}`, `/api/v1/time/ref/…` und `/api/v1/directory` prüfen kein Ansichtsrecht
  bzw. nicht die Abteilung des Vorgangs; beim Anlegen eines Wartungsplans wird die Abteilung der Ziel-Anlage
  nicht geprüft; `recordDepartments` lässt bei einem Datenbankfehler offen; `/infrastructure/{id}` öffnet
  Anlagen fremder Abteilungen. Kostenstellen (0.82.110) und Checklisten (0.82.108) sind geschützt.
- [ ] Tests (Stand 05.12.): rot `TestITNetRunOnceNotConfigured`, `TestTerminalGlobalSlidesJSON`
  (Reste-Paket in Arbeit, siehe N), `TestUUIDv7Policy`; Wackler im vollen Lauf, einzeln grün:
  `TestITNetRecipientsFallback`, `TestBuildKeepsLastThreeAndDeleteRemoves`, `TestWatchGrace`,
  `TestCategories`, `TestWatchUnknownNoAlarm`, `TestAlarmRecipients`, `TestIntervalManagerStopStopsFiring`.
- [ ] Content-Security-Policy (13), UUID-Regel (14), Zeitzone im Docker-Testsystem (12) – Stand 02.12., nicht nachgeprüft.

## D. Neu (30.11.2026, Ziel des Anwenders)
- [x] **Schnellstart-Symbolleiste je Bereich** (0.82.83, `quickstart.go`).
- [~] **Grundeinstellung mit Widgets:** offen Übersichtsseiten je Bereich und Leitstand im Raster (siehe B).
- [ ] **„Glänzt im neuen Design“:** Abnahme aller Seiten im neuen Rahmen ohne Überlauf und
  Konsolenfehler; Kleinbefunde aus A2 behoben.
- [x] **Band Start bei 1366 px zu breit:** seit 0.82.160 zeigt das Band nur Symbole; der Textmodus wurde
  nicht neu im Browser gemessen.
- [x] **Balkenbeschriftung „Fertig100 %“** (0.82.84).
- [ ] **Strg+K, Randfall:** 10 Kandidaten werden vor der zweiten Rechteprüfung abgeschnitten
  (`palette.go`), Treffer ab Rang 11 können fehlen.
- [~] **KI-Zugang (MCP)**: 0.82.91, 0.82.94, 0.82.105, 0.82.108, 0.82.112 erledigt. Offen: Connector Teile
  2–7 (kein OAuth in `internal/web/mcp*.go`), Abnahme mit echtem Claude Desktop/Code. Nicht Teil von 0.90.0.
- [~] **Vorlagen und Buchung** (Entwurf `specs/2026-11-30-vorlagen-buchung-design.md`, bestätigt):
  - [x] Paket 1 = 0.82.95, Paket 2 = 0.82.96, Paket 3 = 0.82.97 (dazu 0.82.106), Umbuchen und Inventur
    = 0.82.103.
  - [ ] Paket 4 Weitere Aktion-Seiten.
  - [ ] Paket 5 Vorlagen (Inhalt).
  - [ ] Paket 6 Korrektur einheitlich mit Grund, echtes Storno.
  - [ ] Paket 7 Zuordnen und „wer und wann“ (den Hinweis am Seitentitel gibt es schon, A3).
  - [ ] Paket 8 Freigabe der Zeiten, Druck, Textbausteine.
  - [ ] Ressourcen buchen und Lizenzen – zu entscheiden (Entwurf Abschnitt 5).

## E. Umbau aller Seiten auf „Baum und Detail“ (Anwender 01.12.2026)

Entwurf `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`. Entschieden: Raster auch für
Baum und Detail; Baum immer vollständig (Kürzen auf Wunsch); erst dieser Umbau, dann „Vorlagen und
Buchung“ 4–8; Bereiche ohne Sicht unsichtbar, Funktionen ausgegraut.
- [x] Paket 1 = 0.82.98 Baustein und Vorgänge, Kurzdetail 0.82.99.
- [x] Paket 2 = 0.82.100 Material (`stock_frame.go`, `stock_tree.go`), Umbuchen/Inventur 0.82.103.
- [x] Paket 3 Verwaltung = 0.82.119 und 0.82.125 (`settings_tree.go`, `people_tree.go`, `roles_tree.go`).
- [ ] Paket 4 Rastermodus (Baum, Detail und Bausteine frei anordnen, je Seite gespeichert).
- [~] Paket 5 übrige Bereiche:
  - [x] Labor (`lab_tree.go`), Messmittel (`gauges_tree.go`), Infrastruktur (`infra_tree.go`, 0.82.156).
  - [x] Stillstände, KVP, Projekte (`downtime_tree.go`, `kvp_tree.go`, `projects_tree.go`, 0.82.157).
  - [ ] Planung: Zeitbuchungen, Anwesenheit, Kalender, Planer, Schichten.
  - [ ] Anlagen: Schnellübersicht, Messstellen, IT-Assets, VPN, ESPPDH.
  - [ ] Wissen: Dokumente, Vorlagen & Signaturen, Schulungen; Rechtskataster (F).
  - [ ] Daten: Import, Export, Abgleich, Datennetz.
  - [ ] Material-Rest: Beschaffung, Bestellvorgänge, Hersteller & Lieferanten.
- [x] 0.82.102 Archivierte Vorgänge an der Anlage, Zurückholen, automatische Archivierung.
- [ ] Frage an den Anwender: einmalige Nachtragsfrist für Vorgänge, die kurz vor 0.82.102 erledigt
  wurden – heute vermutlich gegenstandslos.
- [x] 0.82.103, 0.82.104 (Archivfrist bei Importen), 0.82.106 (Material-Sicht).
- [x] Kalender-Verschieben (Fehler 42883) behoben (0.82.113).
- [x] Anlagen-Historie ohne Ansichtsrecht der Art behoben (0.82.113/114).

## F. Rechtskataster im Bereich Wissen (Anwender 02.12.2026)

Wunsch: „Setze bitte die aktuelle Maschinenrichtlinie noch unter Wissen als Rechtskataster zum
Erweitern – BGV und VDE Vorschriften, Abnahmen usw.“
Stand 14.12.2026: auf `main` noch nichts. **Grundstein im Branch `feature/inventur-nachweis`** (nicht
gemergt): Seite *Wissen › Rechtsquellen* (`/rechtsquellen`, `internal/web/legal.go`, Migration
`legal_sources` mit Kürzel, Titel, Fundstelle, Link, Abrufdatum, Kennzeichnung, Art Gesetz/Verwaltung/Praxis;
Rechte `legal.view/.edit/.admin`). Das Rechtskataster **erweitert** diese Seite, nicht daneben.
- [~] Seite im Bereich Wissen – Liste der Rechtsquellen im Branch. Offen: Art (EU-Recht, Gesetz,
  Verordnung, DGUV, VDE/DIN, TRBS, Abnahme), gültig von/bis, Kurzfassung „Was heißt das für uns?“,
  zuständige Person, nächste Überprüfung, betroffene Anlagen.
- [ ] Startbestand **Maschinen**: Maschinenrichtlinie 2006/42/EG (bis 19.01.2027) und
  Maschinenverordnung (EU) 2023/1230 (ab 20.01.2027), beide mit Gültigkeit.
- [ ] Erweiterbar um DGUV-Vorschriften, VDE-Bestimmungen, BetrSichV, ArbSchG, TRBS und Abnahmen.
- [ ] Feld **Grundlage** der Prüfpflichten und Gefährdungsbeurteilungen wählt einen Kataster-Eintrag;
  Abnahmen als eigene Art der Prüfpflicht.
- [~] Entschieden (02.12.2026): eigene Rechte `legal.*` (im Branch angelegt; dort folgen sie den Rechten
  `ms.view/edit/admin` – beim Kataster gegen „wer die Prüfpflichten pflegt“ abgleichen); Einträge mit Link,
  bei DIN/VDE nur Verweis und eigene Kurzfassung; gleich als Baum-und-Detail-Seite.
- [ ] Erinnerung an die verantwortliche Person nach Prüfzyklus (Logik der Prüfpflichten wiederverwenden).

## G. Abgleich: Zielart je Zeile, rückwirkend umstellen, Beendigung aus dem Fremdsystem (Anwender 02.12.2026)

Wunsch: „Beim Import muss eine Logik einbaubar sein … wenn ein oder/und zwei + xx Tabelleneinträge ein gewisses Etwas anzeigen, ist es eine Störung, andernfalls ein Ticket bzw. eine Rüstzeit oder … Das muss rückwirkend auf alle importierten dieses Typs wirken, ohne deren Status zu ändern, nur die Art. Auch muss die Beendigung eines Vorgangs aus dem Fremdsystem erfasst werden, z. B. durch ein Datum im Fremdsystem: das Datum wird als Beendigungsdatum verwendet und setzt den Status fertig ohne Materialbuchung, Zeit wird nicht erfasst. Gilt rückwirkend auf alle Importe des Typs.“
- [x] 0.82.101: Regel-Liste je Zielart (Störung, Ticket, Rüstzeit, Stillstand, Ordnung & Sauberkeit),
  rückwirkend umwandeln mit Vorschau, „Beendet am“ aus dem Fremdsystem, Zuständigkeit nach Kategorie,
  Kommentare aus zweiter Tabelle – auf `main` (02.12.2026) und Testverbund, im Browser gegen den
  Labor-SQL-Server geprüft.
- [ ] Offen zu 0.82.101: Produktiv-Testserver (Anwender, mit Sicherung; der erste Lauf übernimmt erstmals
  Fremdkommentare, ältere still); Frage an den Anwender: Der Kommentar-Import verlangt noch „Schreiben
  erlaubt“ an der Verbindung – soll das entfallen?
- [x] 0.82.104 Archivfrist bei Importen (Frist ab der Erledigung im PDH; „Auf alle bisherigen Importe
  anwenden“ wirkt auf automatisch Archiviertes) – auf `main`.
- [x] 0.82.105 KI-Vorschlag für Unteranlagen und Zuordnungsliste (Übernehmen auf der Seite
  `/ki-vorschlag/{id}`), Reiter „Vorgänge“ an der Anlage ohne Grenze – auf `main`.
- [~] 0.82.109 Rückmeldung ins Fremdsystem (Beenden, Wiederöffnen, Maßnahmen und Lösung als Kommentar;
  Schritt 5 „Rückmeldung“) – auf `main` und Testverbund; offen: Abnahme am echten SQL-Server (Echo mit
  `rowversion`), Produktiv-Testserver; Rückmeldung speichern, Trockenlauf und Schreibversuch am Testverbund
  nicht ausgeführt.
- [ ] Produktiv-Testserver (Anwender): „Auf alle bisherigen Importe anwenden“ (erst Vorschau), alten
  Schlüssel des KI-Zugangs zurückziehen; Feldsatz-Werte an den 8 neuen Anlagen fehlen noch.
- [ ] Teil B „Bereiche und Nummern“ (Zahlen der Anlagen als Feldsätze in der Infrastruktur) – eigenes Paket,
  nicht begonnen.

## H. Cybersecurity, Pflichtenhefte und Projektmodus für Anlagen (Anwender 05.12.2026)

Wunsch: „wie bei prüfpflichten und gefährdungsbeurteilungen, cybersecurity und Pflichtenhefte ebenso für Anlagen im Bau
bzw Neuanschaffungen einen projektmode, welche Zugang zu der Anlage im Infrastruktur Baum nur den projektmitgliedern erteilt.“
Entwurf `docs/superpowers/specs/2026-12-05-projektmodus-pflichtenhefte-design.md`.

Bestand (gelesen): Projekte mit einer Anlage und höchstens Ersteller, Verantwortlicher, Zuständiger, Gruppe –
keine Mitgliederliste. Sicht auf Anlagen nur über Abteilung (`infrastructure.view`); rund 340 Abfragen auf
`infrastructure` in 79 Dateien – die Sperre braucht eine zentrale Regel.

- [x] Teil A = 0.82.111: Reiter „Prüfungen & Nachweise“ mit vier Arten (Prüfpflicht, Gefährdungsbeurteilung,
  Cybersecurity, Pflichtenheft), Recht `infrastructure.cyber`, Dateien an Einträgen, Pflichtenheft
  freigeben/abnehmen/neue Fassung (Plan `docs/superpowers/plans/2026-12-05-pflichtenhefte-cybersecurity.md`)
  – auf `main` und Testverbund, im Browser abgenommen. Nicht gesehen: mehrere Dateien auf einmal, Dateien
  über 20 MB, Erinnerungsnachricht, Rolle nur in einer Abteilung. Offen: Produktiv-Testserver.
- [ ] Projektmodus B1: Anlage samt Unteranlagen nur für Projektmitglieder, bis zur Übergabe – Bauplan
  geschrieben (12 Aufgaben, noch nicht auf `main`), 4 Fragen an den Anwender offen (früher offen: unsichtbar
  oder Vermerk „Im Bau“).
- [ ] Projektmodus B2 und C danach (nicht begonnen).

## I. KI-Connector (Entwurf `docs/superpowers/specs/2026-12-05-mcp-connector-schreiben-design.md`, Plan `docs/superpowers/plans/2026-12-05-mcp-connector.md`)

Ziel: KI-Zugang als Connector (OAuth „Weg 1“, mehr Rechte: Vorlagen, Exporte, Signaturen, Einstellungen;
Anmeldung innen per Karte, Terminals übers Tailnet, außen Passkey „A“). Plan bestätigt.
- [x] Teil 1 = 0.82.112 Anmeldung absichern: innen/außen je Netz, Kartennetze, Bremse je Konto und Absender,
  eine Passwortprüfung für alle Wege, Terminal-Herkunft, Schalter „Karten nur über das Tailnet“ – auf `main`
  und Testverbund, im Browser abgenommen (120 Ansichten).
- [ ] Teile 2–7 – Plan bestätigt, nicht begonnen.
- [ ] Vor dem Einspielen am Produktiv-Testserver: Systembenutzer mit Karte prüfen; Schalter „Karten nur
  über das Tailnet“ erst einschalten, wenn Tailscale auf jedem Server angemeldet ist; hinter einem Proxy
  ohne `X-Forwarded-For` teilen sich alle Anmeldungen von außen einen Absender (ab der zehnten gleichzeitigen
  heißt es „gebremst“).
- [ ] Zurückgestellte Kleinpunkte: `progress.md` im Ledger `.superpowers/sdd/2026-12-05-mcp-connector/`.

## J. Bildschirmschoner (05.12.2026)
- [~] Weg 1 (Bildschirmschoner im PDH): Entwurf und Plan bestätigt, im Bau, noch nicht auf `main`
  (vorläufig 0.82.113, Migration 256).
- [ ] Weg 2 (Windows-Bildschirmschoner): Prototyp und Plan in Arbeit.
- [ ] Weg 3 (Android): ganz zum Schluss.

## K. Terminals (Ziel: Vorstellung am 12.12.2026)
- [ ] Term 1 Terminal-Assistent Paket 1 (Störung, Ticket, Stillstand, Rüsten): Entwurf am 05.12.2026
  bestätigt, Bauplan wird geschrieben (vorläufig 0.82.114), nicht begonnen.
- [ ] Term 1 Paket 2: Wartungen starten/fertig melden, Vorgänge, Zeiterfassung, eigener kurzer
  Assistent „Entnahme für diese Anlage“.
- [ ] Term 2 HMI: nur an gekoppelten Anlagenterminals, dort auch Unter- und Nachbaranlagen.
- [ ] Term 3 Verbindung über Tailscale: wartet auf das Repository der Terminal-Software.
- [ ] Term 4 KI-Verknüpfungen beim Melden einer Störung: ähnliche frühere Störungen, passende Ersatzteile,
  Anleitungen/Dokumente, zuständige Person/Gruppe.

## L. Zeitbuchung: Regelarbeitszeit und Wochenende (05.12.2026)

Entwurf „Regelarbeitszeit und Wochenende“ bestätigt (Datei noch nicht auf `main`).
- [ ] Zeit 1: harte Regeln, eine Schreibstelle, Einstellung „Regelarbeitszeit je Tag“ vorgezogen – Plan
  bestätigt, Bau folgt (vorläufig 0.82.115, Migration 257).
- [ ] Zeit 2: Grenzen, Bestätigung, Genehmigung durch Vorgesetzte.
- [ ] Termine am Wochenende (Sonderdienst, Recht „Sonderdienst planen“).

## M. Entwürfe mit offenen Fragen (05.12.2026)
- [ ] Importe eines Fremdsystems löschen (Wunsch 04.12.2026, Punkt 51): Entwurf geschrieben (noch nicht auf
  `main`), 6 Fragen an den Anwender offen. Zu prüfen: Reicht das rückwirkende Anwenden seit 0.82.104? Wer
  normal angelegte Vorgänge sieht, sieht importierte genauso.
- [ ] Rundgang/Wartung unterbrechen und auf anderem Gerät weitermachen (Punkt 29; jeder darf weitermachen):
  Entwurf geschrieben (noch nicht auf `main`), 6 Fragen an den Anwender offen.

## N. Reste-Paket (05.12.2026, in Arbeit)
- [~] Kalender-Verschieben (0.82.113) und Anlagen-Historie ohne Ansichtsrecht (0.82.113/114) erledigt;
  die roten Tests wurden nicht neu geprüft.
- [ ] Befunde 0.82.110 (Bestand, nicht behoben): Warnung in der Fußzeile des neuen Rahmens zweimal,
  Balken dabei grün; Techniker bekommt an der Störung 403 auf `/copilot/suggest` (eine Konsolenzeile).

## Paketschnitt 0.90.0 (Vorschlag, Stand 14.12.2026)

Jedes Paket ist eine eigene Korrekturversion mit Handbuch, Änderungsprotokoll, Tests und Prüfung.
Höchstens drei Pakete gleichzeitig, jedes in einem eigenen Arbeitsordner.

**Gemeinsame Berührungspunkte**, die fast jedes Paket braucht und die sich nicht vermeiden lassen:
`handler.go` (Routen), `page_templates.go`, `page_actions.go`, `ribbon.go`, `help.gohtml`/`help.go`,
`web/i18n/*.json`, `CHANGELOG.md`, `VERSION`, `migrations/checksums.txt`. Dort nur kurze, angehängte
Zeilen; gemergt wird nacheinander, Versions- und Migrationsnummer werden erst beim Merge vergeben.
„Gleichzeitig“ heißt: die **eigenen** Dateien der Pakete überschneiden sich nicht.

**Nicht doppelt planen:** laufendes Paket an `internal/modules/extsync` und `work_board*`/`work_brief*`;
Seite „Rechtsquellen“ (Branch `feature/inventur-nachweis`).

„Entwurf“ = genehmigter Entwurf trägt das Paket. „Frage n“ = erst eine Entscheidung nötig (Liste unten).

### Welle 1 – sofort startklar

| Paket | Inhalt | Eigene Dateien | Grundlage |
|---|---|---|---|
| **1a Planung: Zeiten** | Baum Personen/Teams für Zeitbuchungen und Anwesenheit | `time_list.go`, `attendance.go`, neu `plan_tree.go` + `widgets/plan_tree.gohtml`, `timetracking.gohtml`, `attendance.gohtml` | Entwurf (Baum 3.1, Personen/Teams) |
| **1b Anlagen: Messstellen und Schnellübersicht** | Anlagenbaum, Anlage bzw. Messstelle in der Mitte | `energy_meters.go`, `plant_watch*.go`, neu `plant_tree.go`, `energy_meters.gohtml`, `plant_watch.gohtml` | Entwurf (3.1, Infrastruktur) |
| **B2a Prüfpflicht erzeugt Wartungsauftrag** (Fuhrpark, Teil 2) | Erzeuger im Prüfpflicht-Lauf, `obligation_id`, Schalter je Pflicht, Nachweis beim Fertigstellen, „Fälligkeit zum Monatsende“, Art `replacement` | `infra_obligations.go`, `internal/modules/maintenance` (`repo_tasks.go`), `completion.go`, `widgets/completion_wizard.gohtml`, Migration | Entwurf Betriebsmittel 8 und 5.3 |

### Welle 2 – nach Welle 1

| Paket | Inhalt | Eigene Dateien | Grundlage |
|---|---|---|---|
| **1c Planung: Kalender** | Kalender, Planer, Schichten mit demselben Baum | `calendar_board.go`, `planner*.go`, `plan_tree.go` (aus 1a), `calendar.gohtml`, `planner.gohtml` | Entwurf |
| **1d Anlagen: IT, VPN, ESPPDH** | Baum nach Standort, Geräte als Blätter | `it*.go`, `vpn.go`, `esppdh.go`, neu `it_tree.go`, `it*.gohtml`, `vpn.gohtml`, `esppdh*.gohtml`, `ITPage` in `handler.go` | Entwurf (3.1); Netzplan erst mit Uplink (Frage 3) |
| **B2b Schlauchliste** (Fuhrpark, Teil 2) | Liste an der Maschine, „Schläuche erfassen“, Etiketten, Nachfolger beim Wechsel | `record_links.go`, `infra_detail.gohtml`, neu `hoses.go`, `infra_obligations.go` (nach B2a) | Entwurf Betriebsmittel 9 |

### Welle 3

| Paket | Inhalt | Eigene Dateien | Grundlage |
|---|---|---|---|
| **1e Daten** | Baum der Verbindungen für Import, Export, Abgleich, Datennetz (erst nach dem laufenden extsync-Paket) | `import_export.go`, `export_*.go`, `import_mappings.go`, `sync_pages.go`, `datanet_pages.go`, neu `data_tree.go` | Entwurf (3.1) |
| **1f Wissen** | Baum Ordner/Kategorien für Dokumente, Vorlagen & Signaturen, Schulungen (nach Merge `inventur-nachweis`) | `ms.go`, `m365_templates.go`, `trainings.go`, neu `wissen_tree.go`, `ms_list.gohtml`, `ms_doc.gohtml`, `m365.gohtml`, `trainings.gohtml` | Entwurf (3.1) |
| **B3a Bereich Fuhrpark und Rechte** (Teil 3) | neue Bereiche, Rechte `fleet.*`, `buildings.*`, `obligations.*` samt Migration, Fuhrpark mit Baum und Kurzansicht | `nav.go`, `nav_areas.go`, `nav_assignment.go`, `quickstart.go`, `perm_gate.go`, `rbac_guard.go`, neu `equip_tree.go`, `equip_ribbon.go` | Entwurf Betriebsmittel 6 und 11; **Frage 1** |

### Welle 4

| Paket | Inhalt | Eigene Dateien | Grundlage |
|---|---|---|---|
| **B3b Gebäude und Prüfpflichtiges** (Teil 3) | zwei Bäume, übergreifende Fristenliste mit Filtern, Handbuch | `equip_tree.go`, neu `deadlines.go` + Vorlagen | Entwurf Betriebsmittel 6–8 |
| **1g Material-Rest** | Beschaffung, Bestellvorgänge, Hersteller & Lieferanten im neuen Aufbau | `procurement.go`, `purchases.go`, `partners.go`, neu `buy_tree.go`, zugehörige Vorlagen | **Frage 2** (Baum im Entwurf nicht festgelegt) |
| **1h Rechtskataster** | Rechtsquellen erweitern (Felder, Startbestand, Erinnerung, Grundlage der Prüfpflichten), Baum nach Art | `legal.go`, `legal.gohtml`, Migration, `infra_obligations.go` (nach B2) | Entscheidungen 02.12. (Abschnitt F); **Frage 4** |

### Welle 5 – Betriebsmittel abschließen, Widgets (Schritt 2)

| Paket | Inhalt | Eigene Dateien | Grundlage |
|---|---|---|---|
| **B4a Handeingabe** (Teil 4) | Verbindung „Handeingabe“, `manual_entries`, Seite und Liste, Plausibilität, Haltewert, Nachträge | neu `manual_entries.go`, `pdh-entries.js`, `mapping_value.go`, `internal/modules/energie` (`sampler.go`, `recalc.go`), Migration | Entwurf Betriebsmittel 5.4 und 10 |
| **2a Leitstand im Raster** | Blöcke auf 12 Spalten, Vorlage mit `leitstand.manage` | `leitstand_boards.go`, `leitstand_frame.go`, `global_dashboard.gohtml`, `widget_grid.go` | Entwurf 13.1 |
| **2b Widgets der Bereiche** | Stillstände, Rüstzeiten, Projekte, Labor, Fristen, IT, Bestellungen | `dashboard_widgets.go`, `widgets/dashboard_widgets.gohtml` | Entwurf 5.4/13.1 |

### Welle 6

| Paket | Inhalt | Eigene Dateien | Grundlage |
|---|---|---|---|
| **2c Übersichtsseiten je Bereich** | je Bereich eine Cockpit-Seite mit Vorgabe (nach 2a und 2b) | `widget_board.go`, `cockpit.go`, `nav.go` | Entwurf 13.1; **Frage 5** |
| **B4b Fuhrpark-Export und Terminal** | Efficio-Verbindung „Fuhrpark“ (Raster 1 Tag), Schalter `fn_eintrag` | `internal/modules/energie/exporter.go`, `export_efficio.go`, `terminal_functions.go`, Migration | Entwurf Betriebsmittel 10, 16c |
| **4a Statusleiste** | Text am Handy, Nachfrage-Phase, Zusammenfassen, doppelte Warnung | `pdh-frame.js`, `widgets/frame_shared.gohtml`, `pdh.css`, `frame.css` | Entwurf 5.2 |

### Welle 7 – Rastermodus (Schritt 3) und Bausteine (Schritt 4)

| Paket | Inhalt | Eigene Dateien | Grundlage |
|---|---|---|---|
| **3 Rastermodus** (läuft, was Baum-Dateien angeht, allein) | Baum, Detail und Bausteine verschieben, je Seite speichern, Vorgaben Rolle/Firma | `tree_frame.go`, `worktree.css`, neu `tree_grid.go`, Migration | Entwurf Baum 5 und 10 A |
| **4b Rückgängig** | Listen, Detail, Zuordnungen | `pdh-edit.js`, `pdh-list.js` | Entwurf 11.12 |
| **4c Strg+K** | weitere Arten, „Lädt …“, Zeitlimit, Randfall (nach 4a, gleiche Datei) | `palette.go`, `pdh-frame.js` | Entwurf 5.2 |

### Welle 8 – Bausteine fertig, Stammdaten (Schritt 5)

| Paket | Inhalt | Eigene Dateien | Grundlage |
|---|---|---|---|
| **4d Detailseiten und Reiter-Auswahl** | Kopf mit Eckdaten, Reiter nur mit Inhalt (nach dem laufenden work_brief-Paket) | `work_ribbon.go`, Detailvorlagen | Entwurf 5.3, Baum 4 |
| **4e Einstellungen je Bereich** | Band „Einstellungen“ in allen Bereichen | `ribbon.go` | Entwurf 11.3 |
| **5a Stammdaten: Entwurf** | Bestandsaufnahme auffrischen, Reihenfolge und Umfang festlegen (kein Code) | `docs/superpowers/specs/` | **Frage 6** |

Danach, erst nach genehmigtem Entwurf 5a: **5b** Hersteller-Freitext auf `manufacturer_id`
(`internal/modules/inventory`), **5c** zentrale Wertelisten mit Pflegeseite und „+“ (neu `value_lists.go`,
Migration).

### Welle 9 – Kleinbefunde (Schritt 6)

| Paket | Inhalt | Eigene Dateien | Grundlage |
|---|---|---|---|
| **6a Optik** | Leistenbeschriftung, Benutzername, Esc im Assistenten, Gast-Ecke, Messstellen 1024 px, Details 768 px, SVG-Breite | `frame.css`, `worktree.css`, `create_wizard.gohtml`, `frame.gohtml`, betroffene Seiten | Befunde A2 |
| **6b Grundlage** | `pdh-boot` absichern, Farbwächter auch für `ui/*.js`, Messung 4× | `design_guard_test.go`, `frame_shared.gohtml`, `deploy/lab/seitenaufbau` | Entwurf 5.1 |
| **6c Farben** | feste Farbwerte je Dateigruppe senken (in mehreren kleinen Paketen) | `pdh.css` bzw. einzelne Vorlagen | Entwurf 5.1 |

6a, 6b und 6c berühren teils `frame_shared.gohtml` bzw. CSS: vor dem Start die Dateien je Paket abgrenzen.

### Welle 10 – Abschluss (Schritt 7, nacheinander)

| Paket | Inhalt | Eigene Dateien | Grundlage |
|---|---|---|---|
| **7a Neuer Rahmen für alle** | Vorgabe „neu“, Abnahme aller Seiten im Browser | `ui_frame.go` | Entwurf 6, **Frage 7** |
| **7b Klassisch entfällt** | `base.gohtml`, Schalter, Goldens und doppelte Vorlagenzweige entfernen | `base.gohtml`, `frame_shared.gohtml`, `ui_frame.go`, Tests | Entwurf 6 |
| **7c Handbuch und Schlussabnahme** | Handbuch und Skizzen durchgehen, 0.90.0 vergeben | `help.gohtml`, `help_figures.gohtml`, `VERSION` | AGENTS.md |

Außerhalb dieses Schnitts: **Schritt B** der Betriebsmittel (Entwurf 14a: Geräte im Normalbaum ausblenden,
eigenes Verzeichnis „Betriebsmittel“; danach Betriebsstunden als Wartungsauslöser) und „Vorlagen und
Buchung“ 4–8 (**Frage 8**).

### Fragen an den Anwender
1. **Bereiche Betriebsmittel:** Heute gibt es 11 Bereiche links, die Grenze ist 12 (`nav_assignment.go`).
   Die drei beschlossenen Bereiche ergäben 14. Grenze anheben (Vorschlag, drei Bereiche wie beschlossen)
   oder ein Bereich „Betriebsmittel“ mit drei Bändern?
2. **Beschaffung, Bestellvorgänge, Hersteller & Lieferanten:** Was soll links im Baum stehen?
   Vorschlag: Lieferanten mit ihren Bestellungen und Rahmenverträgen darunter.
3. **IT-Assets:** Baum jetzt nach Standort (Anlagenbaum) und der Netzplan erst später mit den Uplinks
   (Vorschlag)?
4. **Rechtskataster:** Darf der Branch `inventur-nachweis` zuerst gemergt werden und das Kataster darauf
   aufbauen (Vorschlag)? Wer bekommt `legal.edit`: wer Dokumente pflegt (wie im Branch) oder wer die
   Prüfpflichten pflegt (Entscheidung vom 02.12.)?
5. **Übersichtsseiten je Bereich:** Welche Bereiche zuerst? Vorschlag: Vorgänge, Anlagen, Material, mit
   Vorgaben von Claude, die Sie danach ändern.
6. **Stammdaten zusammenführen:** Was zuerst? Vorschlag: Hersteller nur noch aus der Partnerliste, dann
   eine Pflegeseite für Kategorien, Einheiten und weitere Auswahlwerte; danach eigener Entwurf.
7. **Abschluss:** Alle Benutzer auf einmal auf den neuen Rahmen, mit einer Übergangszeit mit Schalter
   (Vorschlag: eine Version Vorgabe „neu“ mit Schalter, dann klassisch entfernen)?
8. **Vorlagen und Buchung 4–8** (weitere Aktion-Seiten, Vorlagen, Storno, Freigabe der Zeiten, Ressourcen,
   Lizenzen): erst nach 0.90.0 (Vorschlag)?
9. **Reihenfolge Fuhrpark:** Teile 2–4 wie oben neben Schritt 1 und 2 (Vorschlag) oder erst nach Schritt 1?
10. **Nachtragsfrist** für vor 0.82.102 erledigte Vorgänge: streichen (Vorschlag)?
11. **Content-Security-Policy** (für die Dienste, AGENTS.md Punkt 13): Teil von 0.90.0 oder danach
    (Vorschlag: danach)?

## Entscheidungen des Anwenders vom 14.12.2026 zum Paketschnitt

1. Betriebsmittel: keine neuen Bereiche in der linken Leiste; Fuhrpark, Gebäude und Prüfpflichtiges bekommen **unter Infrastruktur je einen eigenen Baum** (Wortlaut: „unter Infrastruktur je ein eigener Baum“). Ersetzt die drei Bereiche aus dem Betriebsmittel-Entwurf (Festlegung 10).
2. Bestellungen/Hersteller: Baum nach Lieferanten, darunter Bestellungen und Rahmenverträge.
3. IT: Baum nach Standort, Netzplan später.
4. Rechtskataster: erst Inventur mergen; bearbeiten darf, wer Prüfpflichten pflegt.
5. Übersichtsseiten zuerst: Vorgänge, Anlagen, Material.
6. Stammdaten: zuerst Hersteller nur aus der Partnerliste, dann Pflegeseite für Auswahlwerte.
7. Abschluss: eine Version lang neuer Rahmen als Vorgabe mit Schalter, dann klassisch entfernen.
8. „Vorlagen und Buchung“ 4–8 erst nach 0.90.0.
9. Fuhrpark Teil 2–4 parallel.
10. Nachtragsfrist Archiv: offen (Rückfrage; durch Zeitablauf vermutlich gegenstandslos).
11. Content-Security-Policy erst nach 0.90.0.
