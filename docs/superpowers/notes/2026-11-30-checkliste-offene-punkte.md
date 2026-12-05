# Checkliste: offene und teilweise umgesetzte Punkte (Stand 02.12.2026, 0.82.97)

Grundlage: Entwurf 0.90.0 (`docs/superpowers/specs/2026-11-25-einheitliche-oberflaeche-design.md`,
Abschnitte 5–13), Liste „Offene Punkte“ in `AGENTS.md` und der Code von `main`.
Zeichen: `[ ]` offen · `[~]` teilweise umgesetzt (was fehlt, steht dahinter) ·
`[x]` erledigt (nur bei Punkten, die mit dieser Liste erledigt wurden).

Ziel des Anwenders (30.11.2026): **ein funktionierendes System, das im neuen
Design glänzt; eine Grundeinstellung, die mit Widgets angepasst werden kann;
Symbolleisten mit Schnellstart-Funktionen, die für jeden Bereich eigens
ausgewählt werden können.**

## Ergebnisse zum Ziel (Stand 01.12.2026)

| Teilziel | Stand | Erreicht mit |
|---|---|---|
| Schnellstart-Symbolleisten je Bereich | **erledigt** | 0.82.83 Schnellstart je Bereich (Firmenvorgabe + eigene Auswahl), 0.82.84 Symbole je Neu-Art, 0.82.86 Widget „Schnellstart“ |
| Grundeinstellung mit Widgets | **teilweise** | 0.82.76 Raster, 0.82.85 Startseite je Rolle, 0.82.87 Vorschläge je Rolle; offen: Leitstand im Raster, Bereichsübersichten, Widgets der Bereiche |
| Funktionierendes System im neuen Design | **teilweise** | 0.82.88/89 „Geöffnet“, 0.82.90 Dienste im Mittelrahmen, 0.82.92 Anlagen-Auswahl überall, 0.82.93 Board per Ziehen, 0.82.95 Seitenaufbau (jede Seite genau eine Vorlage), 0.82.96 Baustein Liste (Lagerbewegungen, Zeitbuchungen), 0.82.97 Baustein Aktion (Material buchen); offen: übrige Bereiche, Detailseiten, Kleinbefunde, 0.90.0 |
| KI-Zugang (Zusatzauftrag) | **gebaut, Abnahme offen** | 0.82.91 MCP lesend, 0.82.94 Import/Export und Abgleich |

## A. Neues Design (0.90.0)

### A1 Gestaltungsgrundlage (Teil 1, 0.82.62)
- [~] Feste Farbwerte auf 0 – heute noch **1029** in Vorlagen und `ui/` (Wächter
  `TestColorLiteralsRatchet` lässt nur sinken). Ausnahmen: E-Mails, Druck, Handbuch-Skizzen.
- [~] Bausteinkatalog – Seite „Gestaltung“ da; im Design System des Anwenders in Claude noch nicht.
- [ ] Messung 4× gedrosselt mit `deploy/lab/seitenaufbau/messung.js` nach Teil 1/2 (nicht gemessen).
- [ ] Zurückgestellte Kleinpunkte (Ledger Teil 1): `pdh-boot` ohne try/catch, Cache-Schlüssel nur
  Version, Farbwächter zählt `ui/*.js` nicht, `widgets/kvp.gohtml` ganz ausgenommen.

### A2 Rahmen (Teil 2/2b, 0.82.65/0.82.68)
- [~] Statusleiste: Meldungen und Update-Stand da; am Handy ohne Text (Entwurf 5.2 verlangt Text),
  „Update läuft“ schon in der Nachfrage-Phase, gleiche Fehler nicht zusammengefasst.
- [x] Untere Leiste am Handy (4 Bereiche + „Mehr“ + Benutzer) – vorhanden, am 30.11.2026 im Browser gesehen.
- [x] Dropdown „Geöffnet“ im Band Start (0.82.88, im Browser je Person gemerkt).
- [~] Strg+K: Aktionen, Seiten, Anlagen und seit 0.82.87 Störungen und Tickets (Titel); offen: Aufgaben, Wartung, „Lädt …“/Zeitlimit.
- [~] Rückgängig/Verwerfen (11.12): nur beim Bearbeiten des Dashboards; nicht in Listen,
  Detail, Einstellungen, Zuordnungen.
- [~] PDH als App (11.11): Knopf da; Abnahme über HTTPS (202) offen.
- [ ] Kopfleiste des Leitstands zeigt rechts noch den alten Knopf „Anmelden“; Ecke „Anmelden“
  deckt am Rand die Legende des Zeitstrahls.
- [ ] Kleinbefunde: Balkenbeschriftung „Fertig100 %“, „Verwaltung“ in der Leiste gekürzt,
  Neu-anlegen-Assistent nach „Neu“ nicht per Esc schließbar, Schatten der rechten Leiste bis 1024 px,
  Version/Logo fehlen im neuen Rahmen, feste Ecken/Abstände in `frame.css`.
- [~] Einstellungen je Bereich (11.3): nur Start und Verwaltung haben Einträge; übrige Bereiche fehlen.

### A3 Seitenvorlagen und Zuordnen (12, 13.2 – 0.82.75)
- [x] Jede Seite genau eine Vorlage (0.82.95: Register `pageTemplateDefs`, auch Detail, Aktion,
  Druck; Wächter `TestEveryPageExactlyOneTemplate`; Seite Verwaltung → Seitenaufbau).
- [~] Seiten wirklich nach ihrer Vorlage umgebaut: Dashboard und Leitstand (Cockpit),
  Vorgangslisten, Lagerbewegungen und Zeitbuchungen (Liste, 0.82.96), Material buchen
  (Aktion, 0.82.97); übrige Seiten folgen mit den Paketen 4–7 „Vorlagen und Buchung“.
- [ ] Hinweis auf die Vorlage am Seitentitel mit „wer zuletzt wann“ (11.10) – prüfen, ob „wer/wann“ gespeichert wird.

### A4 Vorgänge als Liste und Detail (Teil 3 / 13.3 – 0.82.77/78)
- [~] Liste: Anlagenbaum, Gruppieren, Vorschau rechts, Zeile mit Anlage und Priorität da;
  **Filter-Reiter mit Anzahl** (Alle, Offen, In Arbeit, Wartet, Erledigt) prüfen/ergänzen.
- [ ] Detail nach 5.3 (Kopf mit Eckdaten, Reiter nur mit Inhalt) – Detailseiten unverändert.
- [ ] Aktionen der Vorgänge ins Menüband (Fertigstellen `pdhComplete`, Zuweisen, Warten, Drucken).
- [~] Dieselbe Liste für weitere Seiten: Baustein Liste (`list_block.go`, 0.82.96) läuft in
  Lagerbewegungen und Zeitbuchungen; offen: Ersatzteile, IT-Assets, Benutzer, Bestellungen.

### A5 Übrige Bereiche (Teil 6)
- [ ] Planung (Vorlage Planung/Kalender), Anlagen/Material (Vorlage Baum), Wissen, Daten
  (Vorlage Tabelle/Zuordnung), Verwaltung (Vorlage Einstellungen) – Bereich für Bereich.
- [ ] Auswahlfelder erweitern („… hinzufügen“ im Menüband), erst nach „Stammdaten zusammenführen“.
- [ ] Stammdaten zusammenführen (Lieferant/Hersteller, Kostenstelle nur einmal; Bestandsaufnahme
  `docs/superpowers/notes/2026-11-24-stammdaten-bestandsaufnahme.md`).

### A6 Dienste im Mittelrahmen (Teil 5)
- [~] (0.82.90 auf `main` und Testverbund, im Browser geprüft; offen: `frame-src` erst mit einer Content-Security-Policy, Punkt 13) Bereich „Dienste“ mit Einträgen (Name, Adresse, Symbol, wer sieht), Rechte `services.view`
  und `services.admin`, `frame-src` aus den Diensten, Grafana über `/grafana`, Nextcloud mit
  „In neuem Fenster öffnen“ als Rückfall.

### A7 0.90.0 (Teil 7)
- [ ] Neuer Rahmen für alle, Schalter und klassischer Rahmen (`base.gohtml`) entfallen, Handbuch
  vollständig, Abnahme im Browser (Fiori/Fluent × hell/dunkel × 320–1366 px, 120–160 %).

## B. Grundeinstellung mit Widgets (5.4, 13.1)
- [~] Raster mit zwölf Spalten, Tauschen, Größe, Tastatur – fürs Dashboard da (0.82.76).
- [x] Vorgabe je Rolle (0.82.85, `dashboard_roles.go`, Gestaltung → Startseite je Rolle) und
  mitgelieferte Vorschläge für die eingebauten Rollen (0.82.87; eine Rolle „Einkauf“ gibt es nicht). Ursprünglich:
  (Entwurf 5.4/10.6: Vorgabe der Rolle, sonst der Firma; Vorschläge für Instandhalter,
  Schichtleiter, Einkauf, Administrator; „Auf Vorgabe meiner Rolle zurücksetzen“).
- [x] Schnellstart-Kacheln je Rolle oben auf der Startseite (5.4) – Widget „Schnellstart“ (0.82.86) in der Startseite je Rolle (0.82.85).
- [ ] Leitstand auf demselben Raster (13.1, Vorlage setzt `leitstand.manage`).
- [ ] Rastervorlage je Bereich (Übersichtsseiten der Bereiche mit Widgets, 13.1).
- [ ] Widgets der Bereiche im Katalog (offene Vorgänge, Wartung, Lager, Kennzahlen).
- [ ] Grenzen 40 Widgets/Seite, Kachel lädt unabhängig – prüfen.

## C. Fachliche offene Punkte (aus `AGENTS.md`)
- [ ] 202: 0.82.79–0.82.82 einspielen (Anwender, mit Sicherung); Abgleich in Störmeldungen dort seit 0.82.74 kaputt.
- [ ] Abgleich: echte Spaltennamen der fünf Fremdtabellen (Anwender), Fragen A/B des Entwurfs,
  Quelle aus mehreren Tabellen (JOIN/Sicht).
- [ ] Rundgang/Wartung pausieren und auf anderem Gerät fortsetzen – Entwurf schreiben (Punkt 29).
- [ ] Bäume per Ziehen Teil B: IT-Netzplan mit Uplink (Punkt 34).
- [ ] Betriebssystem-Updates Teil B: Verbund (Punkt 26).
- [ ] Copilot schlägt Fassungen der Messstellen vor (Punkt 24 „Danach“ 1).
- [ ] ESPPDH Teil 2 (Sensorkatalog), Teil 3 (Plausibilität), Vorlagen für Messaufgaben (16, 17).
- [ ] PDH-App Paket 3 Teil A (App) und weitere Pakete (22).
- [ ] Firmenstammdaten Paket B: Bestellung als PDF (19).
- [ ] Abnahmen an echter Hardware/Systemen (11, 21, 24): UniFi/Omada, SNMP, PLCSIM, ESPPDH, SFTP,
  Copilot mit Anthropic-Schlüssel.
- [ ] Tests: `TestITNetRunOnceNotConfigured`, `TestTerminalGlobalSlidesJSON`, `TestUUIDv7Policy`
  rot; Wackler `TestIntervalManagerStopStopsFiring`, `TestITNetRecipientsFallback`.
- [ ] Content-Security-Policy (13), UUID-Regel (14), Zeitzone im Docker-Testsystem (12).

## D. Neu (30.11.2026, Ziel des Anwenders)
- [x] **Schnellstart-Symbolleiste je Bereich** (0.82.83, `quickstart.go`, Seite „Schnellstart anpassen“): im Band „Start“ jedes Bereichs eine Gruppe
  „Schnellstart“ mit Funktionen, die für **diesen Bereich eigens ausgewählt** werden (Neu-Arten,
  Seiten, Aktionen). Die Firma legt die Vorgabe je Bereich fest (`system.ui_defaults`), jeder
  Benutzer kann für sich anpassen und auf die Vorgabe zurücksetzen; Rechte gehen vor.
- [~] **Grundeinstellung mit Widgets:** (0.82.85: Startseite je Rolle; offen: Bereichsübersichten, Vorschläge je Rolle, Leitstand im Raster) Startseite (und Bereichsübersichten) als Grundeinstellung
  aus Widgets, anpassbar je Benutzer, Vorgabe je Rolle und Firma (siehe B).
- [ ] **„Glänzt im neuen Design“:** Abnahme aller Seiten im neuen Rahmen ohne Überlauf und
  Konsolenfehler in allen Ansichten; Kleinbefunde aus A2 behoben.
- [~] **Band Start bei 1366 px mit rechter Leiste knapp zu breit** (Browserprüfung 0.82.83): alle
  Beschriftungen stehen, nur „Im Chat teilen“ ragt hinaus (das Band ist seitlich verschiebbar).
  Vorschlag: Mitteilungen (Chat, Im Chat teilen) als ein Dropdown. Die Neu-Knöpfe tragen seit
  0.82.84 eigene Symbole.
- [x] **Balkenbeschriftung „Fertig100 %“** (0.82.84 behoben) in der Statusleiste ohne Abstand (seit 0.82.65 bekannt,
  im Bild der Prüfung vom 30.11.2026 weiter zu sehen).
- [ ] **Strg+K, Randfall** (Codex 0.82.87): Lehnt die zweite Rechteprüfung innerhalb der eigenen
  Abteilung Kandidaten ab, können Treffer ab Rang 11 fehlen (Abteilungsfilter steht schon in der Abfrage).
- [~] **KI-Zugang (MCP)** (0.82.91, Auftrag 30.11.2026 „baue einen mcp Agent für das pdh“): Endpunkt
  `/mcp` mit den lesenden Copilot-Werkzeugen und persönlichen Zugangsschlüsseln, auf `main` und dem
  Testverbund abgenommen. Offen: Entwurf bestätigen, Abnahme mit echtem Claude Desktop/Code, 202,
  OAuth für claude.ai-Connectors. Stufe 2 mit 0.82.94 gebaut (siehe nächster Punkt).
- [~] **KI-Zugang hilft bei Import/Export und Abgleich** (0.82.94): Zuordnungen anlegen, Fremddatenbank
  lesen, Abgleich-Vorlagen/Entwürfe/Tests/Freigabe-Anfrage, Feldsätze nach Fremdsystem, Protokoll.
  Offen: Abnahme mit echtem Claude Desktop/Code an echtem Fremdsystem, 202 (Anwender).
- [~] **Vorlagen und Buchung** (Anwender 30.11.2026, acht Teilpakete ab 0.82.95): Entwurf
  `docs/superpowers/specs/2026-11-30-vorlagen-buchung-design.md` und klickbare Vorschau –
  **bestätigt 30.11.2026 („Passt“, alle elf Empfehlungen)**.
  - [x] Paket 1 = 0.82.95 Seitenaufbau-Liste – auf `main` und Testverbund, abgenommen.
  - [x] Paket 2 = 0.82.96 Baustein Liste, Lagerbewegungen, Zeitbuchungen – auf `main` und
    Testverbund, abgenommen (Lagerbewegungen mit Daten nur automatisch getestet).
  - [x] Paket 3 = 0.82.97 Material buchen (Entscheidungen 01.12.2026: ohne Nachtragen; Terminal
    mit Schalter „Material buchen“, Karte bucht; alter Dialog weg, Schnittstelle gehärtet;
    Rückgabe auch auf abgeschlossene Vorgänge bis 90 Tage) – auf `main` (Merge `d953d3cc`) und
    Testverbund, abgenommen (Terminal mit Karte, Rückgabe, Reservierung nur automatisch getestet).
  - [ ] Paket 4 Weitere Aktion-Seiten – rückt hinter den Umbau „Baum und Detail“ (Anwender 01.12.2026).
  - [ ] Paket 5 = 0.82.99 Vorlagen (Inhalt).
  - [ ] Paket 6 = 0.82.100 Korrektur einheitlich, Umbuchen und Storno.
  - [ ] Paket 7 (Nummer folgt) Zuordnen und „wer und wann“.
  - [ ] Paket 8 (Nummer folgt) Freigabe der Zeiten, Inventur, Druck, Textbausteine.
  - [ ] Ressourcen buchen und Lizenzen – zu entscheiden (Entwurf Abschnitt 5).

## E. Umbau aller Seiten auf „Baum und Detail“ (Anwender 01.12.2026)

Entwurf `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`, Vorschau-Artefakt
„PDH – Seitenaufbau Baum und Detail“. Entschieden: Raster auch für Baum und Detail; Baum immer
vollständig (Kürzen auf Wunsch); erst dieser Umbau, dann „Vorlagen und Buchung“ 4–8; Bereiche ohne
Sicht unsichtbar, Funktionen ausgegraut.
- [x] Paket 1 = 0.82.98: Baustein „Baum und Detail“ + Vorgänge (Störungen, Tickets, Aufgaben, Wartung,
  Rüstzeiten): Vorgänge als Blätter im Infrastrukturbaum, Detail in der Mitte, Reiter im Menüband
  und als Auswahl, Funktionen ausgegraut ohne Recht, Standard Liste, keine doppelte Überschrift,
  globales Suchfeld im Menüband.
- [x] 0.82.99 Kurzdetail aufklappen (auf main und Testverbund) (Anwender 02.12.2026): Zeile in der Liste bzw. Vorgang im
  Baum klappt unter der Zeile eine Kurzansicht auf; volle Detailseite per Doppelklick oder
  „Öffnen“ im Menüband; Knöpfe nur im Menüband, für die aufgeklappte Zeile. Vor Paket 2.
- [ ] Paket 2 = 0.82.100 Material (Ersatzteile, Lager mit Lagerortbaum, Lagerbewegungen, Abteilung der Lagerorte): gebaut, Merge offen.
- [ ] (gebaut auf Branch `feature/archiv-zurueckholen`, nicht gemergt – offen: Schlussprüfung, Browserprüfung, Merge, Testverbund, 202) 0.82.102 Archivierte Vorgänge an der Anlage sichtbar (nur lesend), Zurückholen mit neuem Recht für Admin/Manager, Status wählen + Grund (Anwender 02.12.2026). Dazu automatische Archivierung abgeschlossener Vorgänge nach einstellbarer Zahl von Tagen je Vorgangsart, Vorgabe 10 Tage.
- [ ] Bestand: Kalender-Verschieben von Tickets, Störungen und Wartung scheitert (Postgres 42883).
- [ ] Bestand: Anlagen-Historie zeigt Vorgänge ohne Ansichtsrecht der Art.
- [ ] 0.82.103 Umbuchen und Inventur als eigene Seiten (danach: Lesewege der Schnittstelle mit Recht und Abteilung).
- [ ] Paket 3: Verwaltung (Core- und Server-Einstellungen ohne Kacheln, Benutzer, Rollen).
- [ ] Paket 4: Rastermodus (Baum, Detail und Bausteine frei anordnen, je Seite gespeichert).
- [ ] Paket 5: übrige Bereiche (Planung, Anlagen, Wissen – mit dem neuen Rechtskataster, siehe F –, Daten, KVP, Projekte, Stillstände) Anwender 02.12.2026: Listenseite mit Baum, Kurzansicht und Menüband ausdrücklich auch für Stillstände, KVP, Projekte usw.; nicht vorziehen, Reihenfolge bleibt.

## F. Rechtskataster im Bereich Wissen (Anwender 02.12.2026)

Wunsch: „Setze bitte die aktuelle Maschinenrichtlinie noch unter Wissen als Rechtskataster zum
Erweitern – BGV und VDE Vorschriften, Abnahmen usw.“ Noch nicht begonnen, erst Entwurf.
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
  an der Anlage (Reiter „Prüfungen & GBU“, Migration 109) wählt künftig einen Kataster-Eintrag statt
  freiem Text; Abnahmen als eigene Art der Prüfpflicht.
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
  **Prüfzyklus** – so wie bei den prüfpflichtigen Anlagen und Geräten (Prüfpflichten im Reiter
  „Prüfungen & GBU“, Migration 109). Vorschlag für den Entwurf: dieselbe Logik (Intervall,
  nächste Fälligkeit, Vorwarnzeit, gelb/rot) wiederverwenden statt eine zweite bauen.

## G. Abgleich: Zielart je Zeile, rückwirkend umstellen, Beendigung aus dem Fremdsystem (Anwender 02.12.2026)

Wunsch: „Beim Import muss eine Logik einbaubar sein … wenn ein oder/und zwei + xx Tabelleneinträge ein gewisses Etwas anzeigen, ist es eine Störung, andernfalls ein Ticket bzw. eine Rüstzeit oder … Das muss rückwirkend auf alle importierten dieses Typs wirken, ohne deren Status zu ändern, nur die Art. Auch muss die Beendigung eines Vorgangs aus dem Fremdsystem erfasst werden, z. B. durch ein Datum im Fremdsystem: das Datum wird als Beendigungsdatum verwendet und setzt den Status fertig ohne Materialbuchung, Zeit wird nicht erfasst. Gilt rückwirkend auf alle Importe des Typs.“
- [x] Bestand erhoben, Entwurf bestätigt, Plan geschrieben.
- [~] Zielart je Zeile über Regeln (heute: Störungsregel 0.82.80 Störung/Ticket) – erweitern um weitere Arten (Rüstzeit …).
- [~] Rückwirkend: bestehende importierte Vorgänge auf die Art der Regel umstellen, Status bleibt.
- [~] Beendigung aus einem Datum des Fremdsystems: Abschlussdatum = dieses Datum, Status fertig, keine Materialbuchung, keine Zeit; rückwirkend für alle Importe des Profils.
- [~] Kategorie aus dem Fremdsystem (z. B. Elektro/Mechanisch) bestimmt Zuständigkeit: richtige Gruppe, Abteilung, Person informieren bzw. als Verantwortliche setzen (Anwender 02.12.2026).
- Stand 02.12.2026: 0.82.101 gebaut auf Branch `feature/abgleich-zielart` (nicht gemergt; [~] = gebaut, offen: Prüfung, Merge, Testverbund).

## G. Cybersecurity, Pflichtenhefte und Projektmodus für Anlagen (Anwender 05.12.2026)

Wunsch: „wie bei prüfpflichten und gefährdungsbeurteilungen, cybersecurity und Pflichtenhefte ebenso für Anlagen im Bau
bzw Neuanschaffungen einen projektmode, welche Zugang zu der Anlage im Infrastruktur Baum nur den projektmitgliedern erteilt.“

Bestand (gelesen): `infra_obligations` (Arten `inspection`, `risk_assessment`, mit Zyklus, Erinnerung, Nachweis), `ms_documents` (Fassungen,
Freigabe), Projekte mit einer Anlage und höchstens Ersteller, Verantwortlicher, Zuständiger, Gruppe – keine Mitgliederliste. Sicht auf Anlagen
nur über Abteilung (`infrastructure.view`); rund 340 Abfragen auf `infrastructure` in 79 Dateien – die Sperre braucht eine zentrale Regel.

- [ ] Cybersecurity je Anlage (Art der Pflicht, Nachweis, Erinnerung) – Entwurf
- [ ] Pflichtenheft je Anlage bzw. Neuanschaffung (Anforderungen, Fassung, Freigabe, Abnahme) – Entwurf
- [ ] Projektmodus: Anlage samt Unteranlagen nur für Projektmitglieder, bis zur Übergabe – Entwurf
