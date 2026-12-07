# Checkliste: offene und teilweise umgesetzte Punkte (Stand 05.12.2026, 0.82.112)

Grundlage: Entwurf 0.90.0 (`docs/superpowers/specs/2026-11-25-einheitliche-oberflaeche-design.md`,
Abschnitte 5–13), Liste „Offene Punkte“ in `AGENTS.md` (Punkte 1–58), `CHANGELOG.md` und der Code von `main`.
Zeichen: `[ ]` offen · `[~]` teilweise umgesetzt (was fehlt, steht dahinter) ·
`[x]` erledigt (auf `main`, meist auch auf dem Testverbund).
Punkte mit „(Stand 02.12., nicht nachgeprüft)“ konnten am 05.12.2026 nicht neu belegt werden und
stehen so, wie sie am 02.12.2026 waren.
„Produktiv-Testserver“ ist die produktive Testversion; Einspielen dort nur durch den Anwender, mit Sicherung.

Ziel des Anwenders (30.11.2026): **ein funktionierendes System, das im neuen
Design glänzt; eine Grundeinstellung, die mit Widgets angepasst werden kann;
Symbolleisten mit Schnellstart-Funktionen, die für jeden Bereich eigens
ausgewählt werden können.**

## Ergebnisse zum Ziel (Stand 05.12.2026)

| Teilziel | Stand | Erreicht mit |
|---|---|---|
| Schnellstart-Symbolleisten je Bereich | **erledigt** | 0.82.83 Schnellstart je Bereich (Firmenvorgabe + eigene Auswahl), 0.82.84 Symbole je Neu-Art, 0.82.86 Widget „Schnellstart“ |
| Grundeinstellung mit Widgets | **teilweise** | 0.82.76 Raster, 0.82.85 Startseite je Rolle, 0.82.87 Vorschläge je Rolle; offen: Leitstand im Raster, Bereichsübersichten, Widgets der Bereiche, Rastermodus für Baum und Detail |
| Funktionierendes System im neuen Design | **teilweise** | 0.82.88/89 „Geöffnet“, 0.82.90 Dienste, 0.82.92 Anlagen-Auswahl, 0.82.93 Board per Ziehen, 0.82.95 Seitenaufbau, 0.82.96 Baustein Liste, 0.82.97 Material buchen, 0.82.98/99 Baum und Detail für Vorgänge samt Kurzdetail, 0.82.100 Baum und Detail für Material, 0.82.102 Archiv zurückholen, 0.82.103 Umbuchen und Inventur, 0.82.106 Material-Sicht; offen: Verwaltung, übrige Bereiche, Detailseiten, Kleinbefunde, 0.90.0 |
| KI-Zugang (Zusatzauftrag) | **teilweise** | 0.82.91 MCP lesend, 0.82.94 Import/Export und Abgleich, 0.82.105 Vorschlag für Unteranlagen, 0.82.108 Seite KI-Vorschläge, 0.82.112 Anmeldung absichern (Connector Teil 1, im Browser abgenommen); offen: Connector Teile 2–7, Abnahme mit echtem Claude Desktop/Code |
| Abgleich mit dem Fremdsystem | **erledigt, Abnahme offen** | 0.82.101 Zielart/Beendigung/Kommentare, 0.82.104 Archivfrist, 0.82.105 Zuordnung per KI, 0.82.109 Rückmeldung ins Fremdsystem; offen: Abnahme am echten SQL-Server, Produktiv-Testserver |

## A. Neues Design (0.90.0)

### A1 Gestaltungsgrundlage (Teil 1, 0.82.62)
- [~] Feste Farbwerte auf 0 – 1029 in Vorlagen und `ui/` (Stand 02.12., nicht nachgeprüft; Wächter
  `TestColorLiteralsRatchet` lässt nur sinken). Ausnahmen: E-Mails, Druck, Handbuch-Skizzen.
- [~] Bausteinkatalog – Seite „Gestaltung“ da; im Design System des Anwenders in Claude noch nicht.
- [ ] Messung 4× gedrosselt mit `deploy/lab/seitenaufbau/messung.js` nach Teil 1/2 (nicht gemessen).
- [ ] Zurückgestellte Kleinpunkte (Ledger Teil 1): `pdh-boot` ohne try/catch, Cache-Schlüssel nur
  Version, Farbwächter zählt `ui/*.js` nicht, `widgets/kvp.gohtml` ganz ausgenommen.

### A2 Rahmen (Teil 2/2b, 0.82.65/0.82.68)
- [~] Statusleiste: Meldungen, Update-Stand und seit 0.82.106 der Grund einer Ablehnung (`pdhErrText`)
  da; am Handy ohne Text, „Update läuft“ schon in der Nachfrage-Phase, gleiche Fehler nicht
  zusammengefasst (Stand 02.12., nicht nachgeprüft). Neu: im neuen Rahmen steht eine Warnung in der Fußzeile
  zweimal und der Balken ist dabei grün (Befund 0.82.110, nicht behoben).
- [x] Untere Leiste am Handy (4 Bereiche + „Mehr“ + Benutzer) – am 30.11.2026 im Browser gesehen.
- [x] Dropdown „Geöffnet“ im Band Start (0.82.88, im Browser je Person gemerkt).
- [~] Strg+K: Aktionen, Seiten, Anlagen, seit 0.82.87 Störungen und Tickets, seit 0.82.98 auch Ersatzteile
  (im Suchfeld des Bands); offen: Aufgaben, Wartung, „Lädt …“/Zeitlimit.
- [~] Rückgängig/Verwerfen (11.12): nur beim Bearbeiten des Dashboards; nicht in Listen,
  Detail, Einstellungen, Zuordnungen (Stand 02.12., nicht nachgeprüft).
- [~] PDH als App (11.11): Knopf da; Abnahme über HTTPS am Produktiv-Testserver offen.
- [ ] Kopfleiste des Leitstands zeigt rechts noch den alten Knopf „Anmelden“; Ecke „Anmelden“
  deckt am Rand die Legende des Zeitstrahls (Stand 02.12., nicht nachgeprüft).
- [ ] Kleinbefunde (Stand 02.12., nicht nachgeprüft): „Verwaltung“ in der Leiste gekürzt,
  Neu-anlegen-Assistent nach „Neu“ nicht per Esc schließbar, Schatten der rechten Leiste bis 1024 px,
  Version/Logo fehlen im neuen Rahmen, feste Ecken/Abstände in `frame.css`. Dazu (0.82.110): Benutzername
  unten links am Handy gekürzt; die Seite „Messstellen“ läuft bei 1024 px waagrecht über; am Ticket und an
  der Rüstzeit neben dem Baum ragt bei 768 px die Karte „Details“ hinaus (0.82.106).
- [~] Einstellungen je Bereich (11.3): nur Start und Verwaltung haben Einträge; übrige Bereiche fehlen
  (Stand 02.12., nicht nachgeprüft).

### A3 Seitenvorlagen und Zuordnen (12, 13.2 – 0.82.75)
- [x] Jede Seite genau eine Vorlage (0.82.95: Register `pageTemplateDefs`, auch Detail, Aktion,
  Druck; Wächter `TestEveryPageExactlyOneTemplate`; Seite Verwaltung → Seitenaufbau).
- [~] Seiten wirklich nach ihrer Vorlage umgebaut: Dashboard und Leitstand (Cockpit),
  Vorgangslisten und Material (Baum und Detail, 0.82.98/0.82.100), Lagerbewegungen und Zeitbuchungen
  (Liste, 0.82.96), Material buchen, Umbuchen, Inventur (Aktion, 0.82.97/0.82.103); offen: Verwaltung
  (Paket 3), übrige Bereiche (Paket 5), Rastermodus (Paket 4) – siehe E.
- [ ] Hinweis auf die Vorlage am Seitentitel mit „wer zuletzt wann“ (11.10) – prüfen, ob „wer/wann“ gespeichert wird.

### A4 Vorgänge als Liste und Detail (Teil 3 / 13.3 – 0.82.77/78, 0.82.98/99)
- [x] Vorgänge im Baum (Anlagenbaum mit offenen Vorgängen als Blättern), Liste als Standard, Detail
  in der Mitte (0.82.98); Kurzdetail klappt unter der Zeile auf (0.82.99).
- [x] Aktionen der Vorgänge im Menüband (Fertigstellen, Zuweisen, Status, Drucken; graue Tasten mit
  Grund) – 0.82.98, Rechte wie am Server.
- [~] Detail nach 5.3 (Kopf mit Eckdaten, Reiter nur mit Inhalt): Reiter im Band, Kurzansicht da;
  Detailseiten selbst nur teilweise umgebaut (Stand 02.12., nicht nachgeprüft).
- [~] Filter-Reiter mit Anzahl (Alle, Offen, In Arbeit, Wartet, Erledigt) – prüfen/ergänzen
  (Stand 02.12., nicht nachgeprüft).
- [~] Dieselbe Liste für weitere Seiten: Baustein Liste (`list_block.go`) läuft in Lagerbewegungen und
  Zeitbuchungen (0.82.96) und, mit Baum, in Ersatzteilen und Lager (0.82.100); offen: IT-Assets, Benutzer,
  Bestellungen.
- [ ] Bekannt (0.82.98): Papierkorb am Ticket (`hx-delete="/tickets/{id}"`) hat keine Route, im Band nicht
  angeboten – Entscheidung des Anwenders offen (entfernen oder Löschen für `tickets.admin`); Löschen bei
  Störung/Aufgabe gibt es im Web nicht.

### A5 Übrige Bereiche (Teil 6)
- [~] Anlagen/Material: Ersatzteile, Lager und Lagerbewegungen mit Lagerortbaum (0.82.100) erledigt;
  übrige Teile des Bereichs offen.
- [ ] Planung (Vorlage Planung/Kalender), Wissen, Daten (Vorlage Tabelle/Zuordnung), Verwaltung
  (Vorlage Einstellungen) – Bereich für Bereich (Paket 3 und 5 in E).
- [ ] Auswahlfelder erweitern („… hinzufügen“ im Menüband), erst nach „Stammdaten zusammenführen“.
- [ ] Stammdaten zusammenführen (Lieferant/Hersteller, Kostenstelle nur einmal; Bestandsaufnahme
  `docs/superpowers/notes/2026-11-24-stammdaten-bestandsaufnahme.md`) – Stand 02.12., nicht nachgeprüft.

### A6 Dienste im Mittelrahmen (Teil 5)
- [~] 0.82.90 auf `main` und Testverbund, im Browser geprüft; offen: `frame-src` erst mit einer
  Content-Security-Policy (Punkt 13). Bereich „Dienste“ mit Einträgen (Name, Adresse, Symbol, wer sieht),
  Rechte `services.view` und `services.admin`, Grafana über `/grafana`, Nextcloud mit „In neuem Fenster
  öffnen“ als Rückfall.

### A7 0.90.0 (Teil 7)
- [ ] Neuer Rahmen für alle, Schalter und klassischer Rahmen (`base.gohtml`) entfallen, Handbuch
  vollständig, Abnahme im Browser (Fiori/Fluent × hell/dunkel × 320–1366 px, 120–160 %).

## B. Grundeinstellung mit Widgets (5.4, 13.1)
- [~] Raster mit zwölf Spalten, Tauschen, Größe, Tastatur – fürs Dashboard da (0.82.76).
- [x] Vorgabe je Rolle (0.82.85, `dashboard_roles.go`, Gestaltung → Startseite je Rolle) und
  mitgelieferte Vorschläge für die eingebauten Rollen (0.82.87; eine Rolle „Einkauf“ gibt es nicht).
- [x] Schnellstart-Kacheln je Rolle oben auf der Startseite (5.4) – Widget „Schnellstart“ (0.82.86) in der Startseite je Rolle (0.82.85).
- [ ] Leitstand auf demselben Raster (13.1, Vorlage setzt `leitstand.manage`).
- [ ] Rastervorlage je Bereich (Übersichtsseiten der Bereiche mit Widgets, 13.1).
- [ ] Widgets der Bereiche im Katalog (offene Vorgänge, Wartung, Lager, Kennzahlen).
- [ ] Grenzen 40 Widgets/Seite, Kachel lädt unabhängig – prüfen (Stand 02.12., nicht nachgeprüft).
- [ ] Startseite: ein Widget zeichnet ein SVG mit negativer Breite (Konsolenfehler „<rect> attribute width“
  bei 1366 und 320 px, Bestand, 0.82.98).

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
- [x] **Schnellstart-Symbolleiste je Bereich** (0.82.83, `quickstart.go`, Seite „Schnellstart anpassen“): im Band „Start“ jedes Bereichs eine Gruppe
  „Schnellstart“ mit Funktionen, die für **diesen Bereich eigens ausgewählt** werden (Neu-Arten,
  Seiten, Aktionen). Die Firma legt die Vorgabe je Bereich fest (`system.ui_defaults`), jeder
  Benutzer kann für sich anpassen und auf die Vorgabe zurücksetzen; Rechte gehen vor.
- [~] **Grundeinstellung mit Widgets:** Startseite je Rolle (0.82.85) und Vorschläge (0.82.87) da; offen:
  Bereichsübersichten, Leitstand im Raster (siehe B).
- [ ] **„Glänzt im neuen Design“:** Abnahme aller Seiten im neuen Rahmen ohne Überlauf und
  Konsolenfehler in allen Ansichten; Kleinbefunde aus A2 behoben.
- [~] **Band Start bei 1366 px mit rechter Leiste knapp zu breit** (Browserprüfung 0.82.83): nur „Im Chat
  teilen“ ragt hinaus (das Band ist seitlich verschiebbar). Vorschlag: Mitteilungen als ein Dropdown
  (Stand 02.12., nicht nachgeprüft).
- [x] **Balkenbeschriftung „Fertig100 %“** (0.82.84 behoben).
- [ ] **Strg+K, Randfall** (Codex 0.82.87): Lehnt die zweite Rechteprüfung innerhalb der eigenen
  Abteilung Kandidaten ab, können Treffer ab Rang 11 fehlen.
- [~] **KI-Zugang (MCP)**: 0.82.91 (lesend), 0.82.94 (Import/Export, Abgleich, Protokoll), 0.82.105 (KI-Vorschlag für
  Unteranlagen und Zuordnungsliste), 0.82.108 (Seite *Verwaltung → KI-Vorschläge*), 0.82.112 (Anmeldung
  absichern, siehe I) – alle auf `main` und Testverbund. Offen: Entwurf des Connectors bestätigen,
  Abnahme mit echtem Claude Desktop/Code, Produktiv-Testserver (alten Schlüssel zurückziehen), OAuth für
  claude.ai-Connectors.
- [~] **Vorlagen und Buchung** (Anwender 30.11.2026): Entwurf
  `docs/superpowers/specs/2026-11-30-vorlagen-buchung-design.md` und klickbare Vorschau –
  **bestätigt 30.11.2026 („Passt“, alle elf Empfehlungen)**. Die Paketnummern 0.82.99/0.82.100 im Entwurf
  sind überholt (gingen an andere Pakete); Pakete 4–8 haben keine Nummer mehr.
  - [x] Paket 1 = 0.82.95 Seitenaufbau-Liste – auf `main` und Testverbund, abgenommen.
  - [x] Paket 2 = 0.82.96 Baustein Liste, Lagerbewegungen, Zeitbuchungen – auf `main` und
    Testverbund, abgenommen (Lagerbewegungen mit Daten nur automatisch getestet).
  - [x] Paket 3 = 0.82.97 Material buchen – auf `main` und Testverbund, abgenommen (Terminal mit Karte,
    Rückgabe, Reservierung nur automatisch getestet). Dazu 0.82.106 Material-Sicht (eine Regel für Material
    am Vorgang, Lesewege der Lager-Schnittstelle mit Recht und Abteilung).
  - [x] Umbuchen und Inventur (Teil von Paket 6/8) = 0.82.103 – auf `main` und Testverbund, abgenommen.
  - [ ] Paket 4 Weitere Aktion-Seiten (ohne Nummer; hinter dem Umbau „Baum und Detail“).
  - [ ] Paket 5 Vorlagen (Inhalt; ohne Nummer).
  - [ ] Paket 6 Korrektur einheitlich mit Grund, echtes Storno (Umbuchen ist erledigt, 0.82.103).
  - [ ] Paket 7 Zuordnen und „wer und wann“ (ohne Nummer).
  - [ ] Paket 8 Freigabe der Zeiten, Druck, Textbausteine (Inventur ist erledigt, 0.82.103).
  - [ ] Ressourcen buchen und Lizenzen – zu entscheiden (Entwurf Abschnitt 5).

## E. Umbau aller Seiten auf „Baum und Detail“ (Anwender 01.12.2026)

Entwurf `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`, Vorschau-Artefakt
„PDH – Seitenaufbau Baum und Detail“. Entschieden: Raster auch für Baum und Detail; Baum immer
vollständig (Kürzen auf Wunsch); erst dieser Umbau, dann „Vorlagen und Buchung“ 4–8; Bereiche ohne
Sicht unsichtbar, Funktionen ausgegraut.
- [x] Paket 1 = 0.82.98: Baustein „Baum und Detail“ + Vorgänge (Störungen, Tickets, Aufgaben, Wartung,
  Rüstzeiten) – auf `main` und Testverbund.
- [x] 0.82.99 Kurzdetail aufklappen – auf `main` und Testverbund.
- [x] Paket 2 = 0.82.100 Material (Ersatzteile, Lager mit Lagerortbaum, Lagerbewegungen, Abteilung der
  Lagerorte) – auf `main` und Testverbund; am Testverbund nur `/health` und Protokoll geprüft, im Browser
  lokal. Geparkt: Wettläufe zwischen Prüfung und Schreiben bei paralleler Umorganisation.
- [x] 0.82.102 Archivierte Vorgänge an der Anlage sichtbar (nur lesend), Zurückholen mit neuem Recht je Art
  für Admin und Manager (Status wählen + Grund), automatische Archivierung nach einstellbarer Zahl von
  Tagen (Vorgabe 10) – auf `main` und Testverbund, im Browser geprüft. Nicht gesehen: Nachtlauf 02:30,
  Zurückholen bei den übrigen Arten, Rolle ohne Recht. Die Taste „Archivieren“ kommt nicht zurück
  (Anwender 03.12.2026).
- [ ] Frage an den Anwender: einmalige Nachtragsfrist für Vorgänge, die in den 10 Tagen vor dem Update
  erledigt wurden (Empfehlung ja).
- [x] 0.82.103 Umbuchen und Inventur als eigene Seiten – auf `main` und Testverbund. Nicht gesehen:
  echter Handscanner, Terminal mit Karte im Browser.
- [x] 0.82.104 Archivfrist bei Importen (Frist ab der Erledigung im PDH; Historie ins Archiv nach
  Enddatum) – auf `main`.
- [x] 0.82.106 Material-Sicht – auf `main` (Hinweise zum Einspielen siehe C).
- [ ] Bestand: Kalender-Verschieben von Tickets, Störungen und Wartung scheitert (Postgres 42883) –
  Reste-Paket in Arbeit (N).
- [ ] Bestand: Anlagen-Historie zeigt Vorgänge ohne Ansichtsrecht der Art – Reste-Paket in Arbeit (N).
- [ ] Paket 3: Verwaltung (Core- und Server-Einstellungen ohne Kacheln, Benutzer, Rollen) – Plan am
  05.12.2026 bestätigt („sofort mitbauen“; Speichern nur im Menüband, Cockpit frei aus Widgets, Organigramm als
  Ansicht und als Blatt, Einzelrechte sehen nur ihre Abschnitte), vorläufig 0.82.116, nicht begonnen.
- [ ] Paket 4: Rastermodus (Baum, Detail und Bausteine frei anordnen, je Seite gespeichert).
- [ ] Paket 5: übrige Bereiche (Planung, Anlagen, Wissen – mit dem neuen Rechtskataster, siehe F –, Daten, KVP, Projekte, Stillstände) Anwender 02.12.2026: Listenseite mit Baum, Kurzansicht und Menüband ausdrücklich auch für Stillstände, KVP, Projekte usw.; nicht vorziehen, Reihenfolge bleibt.

## F. Rechtskataster im Bereich Wissen (Anwender 02.12.2026)

Wunsch: „Setze bitte die aktuelle Maschinenrichtlinie noch unter Wissen als Rechtskataster zum
Erweitern – BGV und VDE Vorschriften, Abnahmen usw.“ Stand 05.12.2026: noch nicht begonnen, erst Entwurf.
- [ ] Rechtskataster als neue Seite im Bereich **Wissen** (heute: Handbuch, Prozesse, Anweisungen,
  Formulare, M365, Schulungen – `nav_areas.go`). Je Eintrag: Kürzel, Titel, Art (EU-Recht, Gesetz,
  Verordnung, DGUV, VDE/DIN-Norm, Technische Regel, Abnahme), Fassung, gültig von/bis, Link zur
  Quelle, Kurzfassung „Was heißt das für uns?“, zuständige Person, nächste Überprüfung, betroffene
  Anlagen.
- [ ] Startbestand **Maschinen**: Maschinenrichtlinie 2006/42/EG (gilt bis 19.01.2027) und die
  **Maschinenverordnung (EU) 2023/1230**, die sie ab **20.01.2027** ablöst – beide mit Gültigkeit,
  damit der Wechsel im Kataster sichtbar ist.
- [ ] Erweiterbar um **DGUV-Vorschriften** (die früheren BGV, z. B. DGUV Vorschrift 1 und 3),
  **VDE-Bestimmungen** (z. B. DIN VDE 0105-100, DIN VDE 0701-0702, DIN EN 60204-1), BetrSichV,
  ArbSchG, TRBS – und **Abnahmen** (z. B. Prüfung vor Inbetriebnahme nach BetrSichV §14,
  CE-Konformität und Abnahme neuer Maschinen).
- [ ] Verbindung zum Bestand: das Feld **Grundlage** der Prüfpflichten und Gefährdungsbeurteilungen
  an der Anlage (Reiter „Prüfungen & Nachweise“, vorher „Prüfungen & GBU“) wählt künftig einen Kataster-Eintrag
  statt freiem Text; Abnahmen als eigene Art der Prüfpflicht.
- Entschieden (Anwender 02.12.2026, „1ok, 2ok, 3ok“):
  1. Eigene Rechte `legal.view` (ansehen), `legal.edit` (pflegen), `legal.admin`
     (Bereichsadministrator, endgültig löschen) – nach den Regeln in AGENTS.md per Migration
     anlegen und den Rollen geben, die heute die Prüfpflichten pflegen.
  2. Das PDH bringt Einträge mit: EU-Rechtstexte mit Link, für DIN/VDE-Normen nur Verweis und
     eigene Kurzfassung (kein Normtext).
  3. Gebaut im Umbau „Baum und Detail“, Paket 5 (übrige Bereiche, mit Wissen), gleich als
     Baum-und-Detail-Seite.
- Erinnerung (Anwender 02.12.2026): an die **verantwortliche Person**, die je Vorschrift
  angelegt und aus dem Benutzerstamm gewählt wird; der Zeitpunkt ist einstellbar nach dem
  **Prüfzyklus** – so wie bei den prüfpflichtigen Anlagen und Geräten. Vorschlag für den Entwurf:
  dieselbe Logik (Intervall, nächste Fälligkeit, Vorwarnzeit, gelb/rot) wiederverwenden statt eine zweite bauen.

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
- [~] Kalender-Verschieben von Tickets, Störungen und Wartung (Postgres 42883); Anlagen-Historie ohne
  Ansichtsrecht der Art; rote Tests `TestITNetRunOnceNotConfigured`, `TestTerminalGlobalSlidesJSON` –
  noch nicht auf `main`.
- [ ] Befunde 0.82.110 (Bestand, nicht behoben): Warnung in der Fußzeile des neuen Rahmens zweimal,
  Balken dabei grün; Techniker bekommt an der Störung 403 auf `/copilot/suggest` (eine Konsolenzeile).
