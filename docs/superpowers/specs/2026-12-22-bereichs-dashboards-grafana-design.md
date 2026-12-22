# Grafana-Dashboards je Bereich unter „Statistik“ – Entwurf

Stand 22.12.2026, Basis `main` 0.82.359. **Nur Entwurf, kein Code.** Wartet auf die Antworten aus Abschnitt 15.
Auftrag des Anwenders (22.12.2026): „Es steht auch auf deiner Liste, verschiedene Grafana-Dashboards für jeden Bereich
unter Statistik zu erstellen.“ In `AGENTS.md` steht das als geplantes Paket 5 („Bereichs-Dashboards in Grafana, Entwurf fehlt“).

Verwandte Entwürfe: Schoner/Grafana-Folie (`2026-12-08-schoner-grafana-folie-design.md`), InfluxDB
(`2026-12-16-influxdb-design.md`), Folien-Designer (`2026-12-22-folien-designer-design.md`, Abschnitt 5b „Grafana-Bild“,
Pakete G1–G3 dort sind **andere** Pakete: Bild-Renderer). Parallel entsteht auf dem Zweig `grafana-widgets` das Widget
„Grafana“ mit Vorlagen-Galerie für Dashboard und Leitstand; dieser Entwurf baut darauf auf: **Jedes hier gebaute Dashboard
und jedes Panel soll dort als Vorlage einbindbar sein** (Abschnitt 9).

## 1. Ziel und Nicht-Ziele

**Ziel.** Je Bereich der Seitenleiste ein kleines, fertiges Set an Grafana-Dashboards (Kennzahlen, Verläufe, Top-N), das mit
dem PDH mitgeliefert, bei jedem Update aktualisiert und im PDH unter **Statistik** je Bereich als Reiter gezeigt wird – ohne
dass jemand in Grafana etwas anlegen muss. Dieselben Dashboards und ihre einzelnen Panels lassen sich als Widget in
Dashboard, Leitstand und Folie einbauen. **Sicht und Datenschutz bleiben wie im PDH:** wer eine Zahl sieht, dürfte die
zugrunde liegenden Datensätze auch im PDH sehen.

**Nicht-Ziele.**

- Kein Ersatz der Listen und Berichte im PDH (Auswertungen mit Rechteprüfung je Datensatz bleiben dort).
- Keine eigenen Diagramme im PDH (das PDH zeichnet nichts nach; Grafana bleibt optionaler Zusatzdienst).
- Kein Schreiben aus Grafana, keine Grafana-Alarme in dieser Stufe (Benachrichtigungen bleiben im PDH).
- Kein freies Erkunden mit Roh-SQL für normale Anwender (Abschnitt 15, Frage 6).
- Keine Personenauswertung ohne Freigabe des Anwenders und Klärung mit Betriebsrat/Datenschutz (Abschnitt 10).
- Keine Rechteentscheidungen im Cache und in Grafana-Variablen (Dauerregel, Abschnitt 3).

## 2. Ist-Zustand (am Code geprüft)

| Thema | Stand |
|---|---|
| Anbindung | Grafana als Docker-Container `pdh-grafana` (`scripts/install-grafana.sh`, Image `grafana/grafana-oss:11.2.0`, nur `127.0.0.1`), Unterpfad `/grafana/`. Das PDH reicht es unter `/grafana/*` durch (`grafana_proxy.go`) und meldet die Person per **Auth-Proxy** an (`X-WEBAUTH-USER/-NAME/-EMAIL/-ROLE`). Interne Adresse `PDH_GRAFANA_INTERNAL_URL`. Fehlt sie, kann eine fremde Adresse in den Core-Einstellungen stehen (`grafana.base_url`). |
| Rollenabbildung | `grafanaRole`: Verwaltung der Rollen = Admin, Kostenstellenverwaltung = Editor, alle anderen = Viewer. Es gibt **keine** Orgs, Teams oder Ordnerrechte aus dem PDH. |
| „Statistik“ im PDH | Bereich **Daten** (`navAreaDefs`, Eintrag `statistics`), Seite `/statistics` = Touch-Kacheln, `/statistics/{id}` = eingebettetes Dashboard (`grafana.go`). Verzeichnis in Tabelle `grafana_dashboards` (Migration 120: Titel, Pfad, Symbol, Farbe, Kiosk, Aktualisierung, „einbetten/neuer Tab“); gepflegt unter Core → „Grafana & Statistik“ von Hand; „Neu in Grafana“ (`grafanaDiscover`) übernimmt gefundene Dashboards. Es gibt **keine Unterteilung nach Bereichen**. |
| Recht | Ein einziges Recht `statistics.view` („Einzelrecht ohne Bereich“, `hierarchy.go`), per Migration 120 an admin, manager, technician. **Gilt nur „überall“** (`canStatistics`, `hasPermEverywhere`), weil Grafana keine Abteilungen kennt – ein Recht nur in einer Abteilung öffnet Grafana nicht. Der Schoner-Benutzer bekommt es nie. |
| Datenquelle | Eine PostgreSQL-Datenquelle „PDH“ (`uid pdh-postgres`), Benutzer `pdh_grafana` (`internal/core/grafanadb`): `default_transaction_read_only`, `SELECT` auf **alle** Tabellen im Schema `public`, außer gesperrte Tabellen (`app_settings`, Anmelde-/Sitzungstabellen) und Spalten mit Geheimnissen (Muster `password|token|hash|…`, `config`/`payload` der Verbindungen). Das PDH richtet die Rolle bei jedem Start ein (`PDH_GRAFANA_DB_PASSWORD`). Keine Abteilungs- oder Zeilensicht. |
| Mitgelieferte Dashboards | **Ein** Dashboard „PDH Übersicht“ (`grafana/provisioning/dashboards/pdh-overview.json`): offene Störungen/Tickets, neue Störungen im Zeitraum, gebuchte Stunden, Störungen/Tickets je Woche, Stunden je Kostenstelle/Tätigkeit/Art, Störungen je Anlage (Top 15). Dateiprovider „PDH“, Ordner „PDH“, `disableDeletion`, `allowUiUpdates: false`, Abfrage alle 60 s; „bei jedem Update überschrieben“. SQL direkt gegen Basistabellen (`faults`, `tickets`, `time_entries`, `infrastructure`). |
| Weitere Verbraucher | Leitstand-Stationen mit Dashboards (`leitstand_grafana.go`, `/global/b/{slug}?stop=N`), Folien-Rahmen im Terminal (`terminal_slides.go`, `grafanaFrameUrl`); der **Schoner zeigt Grafana nie** (Entwurf 08.12.: Grafana trennt nicht nach Abteilungen). |
| Daten je Bereich | Vorgänge: `faults`, `tickets`, `tasks`, `maintenance_tasks/plans`, `downtimes`, `setup_times`, `kvp_ideas`, `projects`. Anlagen: `infrastructure`, Messwerte `asset_readings` (Migration 351), `energy_meters/energy_values/energy_readings`, `it_assets`, ESPPDH. Material: `stock_movements`, Inventur-Tabellen, `purchase_orders`. Messmittel: `gauges`, `gauge_calibrations`. Labor: `lab_orders`, `lab_values`. Zeit/Planung: `time_entries`, `attendance_events`, Schichten. **InfluxDB** ist nur Export (Schreiben, Teil 1) bzw. Import-Quelle; Grafana liest sie nicht, und Zeitreihen im Sekundentakt gibt es nur dort. |
| Abteilung | Die Abteilung eines Vorgangs ist die geerbte der **Anlage** (Sicht `infrastructure_department`, Migration 087; `infrastructure.department_id`). Dazu gelten Ausnahmen: Beteiligte sehen auch Fremdes, Anlagen im Bau sind gesperrt (`sightCond`, `construction_sight.go`), Stammabteilung des Administrators ist Grenze (`admin_home`). **Nichts davon kennt Grafana.** |
| Bereichsrechte | `bereich.<bereich>` je Bereich (`area_rights.go`) – blendet nur aus, sperrt nichts. Bereiche: start, vorgaenge, anlagen, material, messmittel, labor, planung, wissen, daten, design, verwaltung, dienste (12). |
| Sicherung | Grafana-Daten (Volume `pdh_grafana`: eigene Dashboards, Benutzer) stehen in den geprüften Skripten nicht erkennbar in der PDH-Sicherung – **in G1 prüfen** (Abschnitt 6). |

Daraus folgen drei Befunde, die den Entwurf bestimmen:

1. **Heute sieht jede Person mit `statistics.view` alles** (alle Abteilungen, auch Bau, auch alle Zeitbuchungen mit Namen
   über `user_id`, wenn sie ein Panel baut). Das ist heute begrenzt auf wenige Rollen und auf „überall“.
2. Dashboards sind **an Basistabellen gebunden**; jede Schemaänderung bricht still ein Panel.
3. **Statistik ist kein Bereich**, sondern ein Eintrag im Bereich „Daten“; Reiter pro Bereich gibt es nicht.

## 3. Leitgedanke: Sicherheit in der Datenbank, nicht in Grafana

Grafana ist eine Anzeige. Alles, was es an Daten abfragen kann, entscheidet **allein die Datenbankrolle der Datenquelle**.
Jede Sicherheit, die „in Grafana“ liegt (Variablen, Ordnerrechte, ausgeblendete Panels, Team-Zuordnung), kann ein Betrachter
mit „Explore“, „Panel bearbeiten“, einer geänderten URL oder der API umgehen. Deshalb:

- **Dashboards lesen nur aus einer festen Sicht-Schicht** (Schema `stat`, Abschnitt 4), nie aus Basistabellen.
- **Die Abteilungsgrenze steckt in der Datenbankrolle**, mit der die Datenquelle verbunden ist – eine Rolle (und Datenquelle)
  je Sichtprofil. Selbst wer beliebiges SQL absetzt, kommt nicht über das Profil hinaus.
- **Grafana-Variablen dürfen nur filtern, nie berechtigen** (Zeitraum, Anlage aus einer Liste, die schon begrenzt ist).
  Kein `current_setting('pdh.user')`, das ein Panel setzt; keine `${__user.login}`-Filter als Rechteersatz.
- **Nichts davon im Zwischenspeicher** (Valkey-Dauerregel): kein Rechteentscheid wird gemerkt; die Zuordnung Person → Profil
  wird bei jeder Anfrage aus den Rechten berechnet.

## 4. Sichtprofile: das Herzstück der Abteilungsgrenze

Das PDH-Recht gilt „überall“ oder je Abteilung samt Unterabteilungen. Für Grafana bilden wir das als **Sichtprofil** ab:

| Profil | Inhalt | Wer |
|---|---|---|
| `gesamt` | alle Abteilungen, **ohne** Personenbezug | Personen mit `statistics.view` überall (wie heute) |
| `abt:<Abteilung>` | nur Anlagen der Abteilung samt Unterabteilungen (Vorgänge, Material, Messwerte …) | Personen mit dem Statistikrecht in dieser Abteilung |
| `personal` | Personenbezug (Zeit, Anwesenheit, Qualifikation), siehe Abschnitt 10 | nur mit eigenem Recht und Freigabe |

**Technik (Empfehlung „Sicht-Schicht je Profil“).**

- Schema `stat` mit **Sichten** je Kennzahlenart (z. B. `stat.faults_daily`, `stat.downtime_by_asset`, `stat.stock_moves`),
  die schon **aggregiert und ohne Namen/Freitext** sind. Jede Sicht trägt die Spalte `department_id` (geerbt über
  `infrastructure_department`) und `infrastructure_id`.
- Je Profil eine Rolle `pdh_gf_<profil>` mit `LOGIN`, `default_transaction_read_only`, Zugriff **nur** auf das Schema
  `stat_<profil>`. Dort liegen **gleichnamige Sichten**, die auf `stat.*` mit festem Filter zeigen
  (`WHERE department_id IN (SELECT … Abteilung samt Unterabteilungen)`), `security_barrier`. Die Rolle hat **kein** Recht auf
  `public`, `stat` oder `pg_catalog`-Erweiterungen jenseits des Üblichen.
- Eine Datenquelle in Grafana je Profil (`uid pdh-gesamt`, `pdh-abt-<kurz>`, `pdh-personal`). Die Dashboard-JSON enthält die
  Datenquelle als Variable `${DS_PDH}`; die Bereitstellung setzt sie je Profil ein (Abschnitt 6).
- Die Abteilungsliste je Profil wird bei Änderung am Abteilungsbaum **neu berechnet** (Hintergrundlauf, unter denselben
  Sperren wie `adminHomeLockTx`); eine Abteilung ohne aufgelöste Sicht liefert **leer**, nie „alles“ (wie
  `adminHomeBlocksResolved`: nicht aufgelöst ist nie „abteilungslos“).

**Warum nicht Zeilensicherheit (RLS) auf den Basistabellen?** Sie würde jede Abfrage des PDH selbst mitbetreffen
(Eigentümer umgehen RLS, Leistung, Migrationen, Tests) und wäre für Grafana trotzdem ein Rolle-je-Profil-Modell. Sichten sind
gezielter und einfacher zu prüfen.

**Warum nicht „eine Rolle, Filter über Grafana-Benutzer“?** Weil der Filter dann in einer Grafana-Variablen oder einem
Sitzungswert läge, den ein Betrachter ändern kann – genau die Hauptgefahr.

### 4.1 Wie das PDH die richtige Datenquelle erzwingt

Eine Datenquelle je Profil allein reicht nicht, wenn ein Betrachter in Grafana eine **andere** Datenquelle wählen kann. Zwei
Wege; Entscheidung nach einem kurzen Versuch (Spike) in G1:

- **A (Empfehlung): eine Grafana-Organisation je Profil.** Datenquelle und Dashboards eines Profils liegen nur in dessen
  Organisation; die Person ist nur dort Mitglied. Das PDH-Durchreichen setzt die Organisation (`orgId` bzw.
  `X-Grafana-Org-Id`) nach den **aktuellen** Rechten der Anfrage. Datenquellenrechte je Team gibt es in Grafana OSS nicht
  (nur Enterprise), Organisationen aber schon. Offene Technikfrage für den Spike: Zuordnung per Auth-Proxy ohne Teamabgleich
  (Anlage der Mitgliedschaft über die Grafana-Schnittstelle bei jeder ersten Anfrage, Rolle immer Viewer).
- **B: eine Organisation, PDH-Durchreichung filtert** die Abfragen (`/api/ds/query`) nach erlaubter Datenquellen-uid.
  Fragil (öffentliche Dashboards, Alarmregeln, Mischabfragen); nur als Zusatz-Schutz, nicht als Grenze.

In beiden Wegen bleibt die **Datenbankrolle** die eigentliche Grenze.

### 4.2 Was die Sichten bewusst anders machen als das PDH

| PDH-Regel | In der Statistik |
|---|---|
| Beteiligte sehen Vorgänge außerhalb ihrer Abteilung | **Nicht** abgebildet: Statistik zählt nach Abteilung der Anlage, nicht nach Beteiligung. Im Handbuch zu sagen. |
| Anlagen im Bau gesperrt, Projektmitglieder ausgenommen | Profile `abt:*` **schließen Anlagen im Bau aus**; `gesamt` zeigt sie nur mit eigenem Recht. |
| Stammabteilung des Administrators ist echte Grenze | Ein Administrator mit Stammabteilung bekommt **nur** das Profil seiner Abteilung (kein `gesamt`); Quelle ist `adminHomeLimit`. |
| Vorgang ohne Anlage ist „abteilungslos“, für alle sichtbar | Zählt nur in `gesamt` („ohne Anlage“). |
| Freitext, Kommentare, Namen | In keiner Sicht enthalten. |

## 5. Daten je Bereich: Dashboards, Panels, Abfragen

Alle Abfragen **nur lesend** über `stat.*` bzw. `stat_<profil>.*`. Zeiträume über `$__timeFilter`. „KPI“ = Kennzahlkachel,
„ZR“ = Zeitreihe, „Top“ = Top-N-Balken, „Verteilung“ = Kreis/Balken. Panels sind **deutsch**, Einheiten und Schwellen aus
dem PDH (Abschnitt 6). Die Zahl der Dashboards je Bereich ist bewusst klein (1–2); mehr wächst nach Bedarf.

| Bereich (Seitenleiste) | Dashboard | Panels (Auswahl) | Quellen (über Sichten) |
|---|---|---|---|
| **Vorgänge – Störungen/Instandhaltung** | „Störungen & Instandhaltung“ | KPI: offene Störungen, mittlere Bearbeitungszeit (MTTR), Störungen im Zeitraum, davon mit Stillstand; ZR: Störungen je Woche, Stillstand in Stunden je Woche; Top: Störungen je Anlage, Stillstand je Anlage, Ursachen; Verteilung: Priorität, Status; Alter offener Störungen (Histogramm) | `faults`, `downtimes`, `downtime_reasons`, `infrastructure` |
| **Vorgänge – Tickets/Aufgaben/Projekte/KVP** | „Tickets, Aufgaben & Projekte“ | KPI: offene Tickets/Aufgaben, überfällig, Projekte in Arbeit; ZR: neu/erledigt je Woche; Top: nach Gruppe/Abteilung; KVP: Ideen je Monat, Umsetzungsquote | `tickets`, `tasks`, `projects`, `kvp_ideas` |
| **Vorgänge – Wartung** | „Wartung“ | KPI: fällige/überfällige Aufträge, Termintreue (%); ZR: erledigte Aufträge je Woche, geplant vs. ungeplant (Verhältnis); Top: Anlagen mit meisten Aufträgen; Aufwand in Stunden je Art | `maintenance_tasks/plans`, `time_entries` (aggregiert) |
| **Vorgänge – Rüsten/Stillstand** | „Rüsten & Stillstand“ | KPI: Rüstzeit Ø, Stillstand gesamt; ZR: je Woche; Top: Anlagen; Gründe | `setup_times`, `downtimes` |
| **Anlagen – Messwerte/Energie** | „Anlagen & Messwerte“ | ZR: Messwerte einer gewählten Anlage/Messgröße (`asset_readings`, nur gültige, `voided_at IS NULL`), außerhalb des Bereichs liegende Werte; KPI: Anlagen mit auffälligen Werten | `asset_readings`, `field_defs`, `field_measures` |
| | „Energie“ | KPI: Verbrauch heute/Monat je Energieart; ZR: Tages-/Stundenverbrauch je Messstelle, Vergleich zum Vormonat; Top: größte Verbraucher; Schwellenüberschreitungen | `energy_meters`, `energy_values`, `energy_thresholds` |
| **Anlagen – IT** | „IT-Geräte“ | KPI: Geräte gesamt/offline, ohne Update/Garantie abgelaufen; Verteilung: Kategorie; ZR: Ausfälle | `it_assets`, Netzwerkwerte |
| **Material** | „Lager & Bestand“ | KPI: Positionen unter Mindestbestand, Lagerwert; ZR: Zu-/Abgänge je Woche; Top: Verbrauch je Teil, Ladenhüter (keine Bewegung 12 Monate); Verteilung: Lagerort | `stock_movements` (aggregiert), Teile, Lagerorte |
| | „Einkauf“ | KPI: offene Bestellungen, überfällig; ZR: Bestellwert je Monat; Top: Lieferanten | `purchase_orders`, `purchase_deliveries` |
| **Messmittel** | „Messmittel“ | KPI: Prüfmittel fällig in 30 Tagen, überfällig; Verteilung: Zustand; ZR: Kalibrierungen je Monat; Top: Standorte | `gauges`, `gauge_calibrations` |
| **Labor** | „Prüfaufträge“ | KPI: offene Aufträge, Ausschussquote; ZR: Aufträge je Woche, Werte außerhalb der Toleranz; Top: Prüfpläne | `lab_orders`, `lab_values` |
| **Planung (Zeit, Schichten)** | „Zeit & Auslastung“ | KPI: gebuchte Stunden, Anteil Wartung/Störung/Projekt; ZR: Stunden je Woche; Top: **je Kostenstelle/Tätigkeit** (nicht je Person); Anwesenheit nur als Summe je Abteilung und Tag | `time_entries` (aggregiert), `attendance_*` |
| **Wissen** | „Schulung & Dokumente“ | KPI: Schulungen fällig, Dokumente überfällig zur Freigabe; Verteilung: Status | `trainings`, Dokumentenstände (nur Zählwerte) |
| **Daten (Statistik)** | „Betrieb gesamt“ (Startdashboard) | die 6 wichtigsten Kennzahlen je Bereich auf einer Seite; verweist auf die Bereichs-Dashboards | alle Sichten |
| **Verwaltung / Dienste** | „System“ (nur Administratoren) | Anmeldungen je Tag, Importläufe, Fehler, Sicherungsstand, Serverlast (aus `/health`-Werten, soweit in der Datenbank) | Systemtabellen **nur über Sichten** (nie `app_settings` & Co.) |
| **Start, Design** | keine eigenen | Start zeigt „Betrieb gesamt“; Design hat nichts Auswertbares | – |

Gemeinsam: Jedes Dashboard hat oben **Zeitraum**, **Abteilung** (nur Auswahl aus dem erlaubten Profil – im Profil `abt:*` eine
feste Zeile) und **Anlage** (Liste aus der Sicht). Die Panels sind klein, auf Tablet/Wandbildschirm lesbar (große Schrift,
`kiosk`-fähig).

**Zeitreihen aus InfluxDB.** Solange InfluxDB nur Export ist, lesen Messwert-Panels aus `asset_readings`/`energy_values`.
Wer im Sekundentakt will, bekommt später (nach InfluxDB-Teil 2) eine zweite Datenquelle „InfluxDB“ **nur im Profil `gesamt`**
(InfluxDB kennt keine Abteilungen, Entwurf 16.12.) und einen Hinweis im Dashboard.

**Sicht-Schicht und Leistung.** Aggregiert wird in Sichten über vorhandene Indizes; schwere Kennzahlen (Ø-Bearbeitungszeit
über Jahre) als **materialisierte Sicht**, stündlich aufgefrischt vom Hintergrundlauf (nur auf dem aktiven Server). Die
Rolle bekommt `statement_timeout 15 s`, `idle_in_transaction_session_timeout`, wenige Verbindungen (`maxOpenConns 5`).

## 6. Provisionierung („Dashboards als Code“)

- **Quelle im Repo:** `grafana/provisioning/dashboards/<bereich>/<name>.json`, je Datei ein Dashboard mit **festem `uid`**
  (`pdh-<bereich>-<name>`), `schemaVersion`, `version` und Tag `pdh`. Datenquelle als Eingabe `${DS_PDH}`.
- **Ordner je Bereich** über den Dateiprovider (`foldersFromFilesStructure: true`), Ordnername = Bereichsname aus dem PDH
  (deutsch). Der heutige Ordner „PDH“ mit „PDH Übersicht“ bleibt (Umbenennung in „Betrieb gesamt“ als Titeländerung bei
  gleichem `uid`, damit gespeicherte Verweise und Kacheln halten).
- **Idempotent:** Provider liest alle 60 s; gleiche Datei = gleiches Ergebnis. `disableDeletion: true`,
  `allowUiUpdates: false` (Anwender-Änderungen gehen nicht verloren, weil sie in eigene Ordner gehören; mitgelieferte
  werden überschrieben). Eine Dashboard-Datei wird nie umbenannt (neuer `uid` = neues Dashboard).
- **Je Profil erzeugen:** Ein kleiner Schritt im PDH-Start (oder `scripts/…`) erzeugt aus den Vorlagen die Dateien für jedes
  Profil/jede Organisation (Datenquelle eingesetzt) und schreibt die Datenquellen-Dateien. Dieser Schritt ist
  **Go-Code mit Test**, keine Handarbeit; er läuft bei Programmstart und beim Ändern des Abteilungsbaums.
- **Prüfungen im Test (`go test`):** JSON gültig; `uid` eindeutig und mit Präfix; jede `rawSql` nennt nur `stat.*`-Sichten
  (Erweiterung von `TestGrafanaBlocklist`); keine Basistabellen, kein `pg_*`; Datenquelle nur `${DS_PDH}`; jede Sicht
  existiert (Migration); Titel und Texte deutsch (kein Englisch-Rest); Panel-`id`s eindeutig; Größe je Datei begrenzt.
- **Versionierung:** Die Dashboards gehören zur Programmversion (steht im Änderungsprotokoll `### Neu`); ein Panel, das
  geändert wird, behält seine `id`.
- **Update im Verbund und Grafana-Update:** Dashboards und Sichten kommen mit dem Programmstand; Migrationen legen die Sichten
  an (nie ändern, neue Nummer). Beide Server haben dieselben Dateien; **nur der aktive Server erzeugt** Profile und
  aktualisiert Materialisierte Sichten. Beim Grafana-Update (`Image pinnen`, Zusatzdienste-Update) nach dem Neustart die
  Gesundheit prüfen und ein **Testpanel** abfragen; schlägt es fehl, Image zurück (wie bei den anderen Zusatzdiensten).
- **Sicherung/Wiederherstellung:** Dashboards sind im Repo, brauchen also keine Sicherung; die Grafana-Daten (Organisationen,
  eigene Dashboards, Einstellungen) liegen im Volume `pdh_grafana` – **ist es nicht in der PDH-Sicherung, wird es
  aufgenommen** (G1). Nach Wiederherstellung auf anderem Server baut der Startschritt Profile und Datenquellen neu auf; die
  Passwörter der `pdh_gf_*`-Rollen werden bei jedem Start gesetzt (wie heute `EnsureReader`) und stehen nur verschlüsselt im PDH.

## 7. Rechte

- **Basisrecht bleibt `statistics.view`** (unverändert, überall bzw. je Abteilung nach der neuen Regel). Es öffnet „Statistik“.
- **Neu: je Bereich ein Anzeigerecht** `statistics.<bereich>` („Statistik <Bereich> ansehen“), z. B. `statistics.faults`,
  `statistics.stock`, `statistics.time`. Migration legt sie an und gibt sie allen Rollen mit `statistics.view`, damit
  niemand ausgesperrt wird. Einordnung in `hierarchy.go` (Tätigkeitsrecht ⇒ `statistics.view`), Kategorie „Daten“.
  Anzeigerecht und `bereich.<bereich>` sind **verschieden**: `bereich.*` blendet Seitenleiste aus, `statistics.<bereich>` den
  Reiter und die Berechtigung zur Datenquelle (siehe unten).
- **Abteilung:** Das Recht darf **in einer Abteilung** vergeben werden (heute nur „überall“). Damit das sicher ist, wirkt es
  erst mit dem Sichtprofil aus Abschnitt 4; bis das gebaut ist, bleibt die Regel „nur überall“ (**Schalter**
  `statistics.dept_scope`, Vorgabe aus, wie bei anderen Sicherheitspaketen erst „nur melden“).
- **`statistics.personal`** (Personenbezug) als eigenständiges Recht, Vorgabe **keiner Rolle**; zusätzlich Freigabe nach
  Abschnitt 10.
- **`statistics.admin`:** Bereichsadministrator (Gestaltung, Verzeichnis, Freigabe der Vorlagen); darf als Einziger Dashboards
  endgültig löschen (`h.isAreaAdmin`).
- **Grafana-Rolle:** Alle Betrachter sind in Grafana **Viewer**. Nur wer `statistics.admin` hat, ist Editor in der eigenen
  Organisation „Verwaltung“. **Kein Grafana-Admin aus Rechten der Rollenverwaltung mehr** außer im Notfallzugang
  (heute `Admin` für `permManageRoles`): Änderung nur nach Zustimmung (Frage 5).
- **Anmeldung nur über das PDH** (Auth-Proxy), keine eigenen Grafana-Passwörter; Selbstregistrierung und anonymes Lesen aus.
  Der Notfallzugang `admin` am Server (127.0.0.1) bleibt.
- **Zuordnung beim Durchreichen:** pro Anfrage `hasPerm`/`hasPermRec`-gleiche Rechenregel (`statisticsProfiles(r)` →
  Liste der Profile), **nie** zwischengespeichert; ohne Treffer 403. Neue Grafana-Wege (z. B. `/grafana/api/…`) werden
  im Durchreicher durch eine Erlaubnisliste von Pfaden begrenzt (`/d/`, `/d-solo/`, `/api/ds/query`, `/api/health`,
  statische Dateien; **nicht** `/api/datasources`, `/api/admin`, `/api/user/*` ändernd).
- **Rechte-Prüfung der Einbettung:** Widgets, Folien und Leitstand fragen dieselbe Funktion (Abschnitt 9), nicht ein eigenes Recht.
- Handbuch-Kapitel „Administration“ und `### Sicherheit` im Änderungsprotokoll werden mitgepflegt.

## 8. Darstellung im PDH

- **Statistik** wird ein eigener Eintrag, in jedem Bereich als **fester Reiter „Statistik“** (wie „Protokolle“): Der Reiter
  zeigt die Dashboards **dieses Bereichs** als Unterreiter („Störungen & Instandhaltung“ | „Tickets …“). Die Seite `/statistics`
  zeigt weiter **alle** erlaubten Dashboards als Kacheln, gruppiert nach Bereich (heutige Kacheln bleiben, Pflege von Hand
  bleibt für **eigene** Dashboards).
- **Verzeichnis:** Die mitgelieferten Dashboards tragen sich beim Start in `grafana_dashboards` ein (Spalten `bereich`,
  `uid`, `quelle = 'pdh'`, `profil`); sie sind dort nicht löschbar, nur ausblendbar. Eigene Dashboards bleiben möglich
  (Quelle `'eigen'`, Bereich frei wählbar).
- **Menüband** (neuer Rahmen): Seitenaktionen der Statistikseite in `page_actions.go`: „Zeitraum“, „Vollbild“,
  „Aktualisieren“, „In neuem Tab“, „Als Widget einfügen“ (Abschnitt 9), „Teilen im Chat“ nur als Link. Keine neuen Knöpfe
  in der Kopfzeile. Im klassischen Rahmen gleiche Seite ohne Menüband (`TestClassicTopbarUnchanged` bleibt grün).
- **Betrieb ohne Grafana:** Das PDH prüft die Erreichbarkeit (heute `grafanaHealth`) mit kurzem Zeitlimit; ist Grafana
  nicht da, zeigt der Reiter **einen Hinweis** („Grafana ist nicht erreichbar oder nicht eingerichtet – Hinweis für
  Administratoren: …“) mit Link in die Einstellungen (nur mit Recht), **nie** einen leeren oder kaputten Rahmen. Dashboards,
  Leitstand und Folien blenden das Widget dann ruhig aus bzw. zeigen den Platzhalter. Das PDH bleibt ohne Grafana voll nutzbar.
- **Stil Fiori/Fluent, hell/dunkel:** Grafana kann per URL `theme=light|dark` und über ein eigenes **Grafana-Thema** gefärbt
  werden. Das PDH übergibt Hell/Dunkel (`&theme=`) und beim Einbetten den **Akzent** aus `--accent` per mitgelieferter
  Vorlage der Panelfarben (Palette der „tokens“: `--ok/--warn/--err/--info`). Panelfarben stehen in der Dashboard-JSON als
  feste Vorgaben aus **einer** Palette (geprüft vom Test gegen die Farbwerte aus `tokens.css`). Hintergrund transparent im
  Rahmen, damit Fiori und Fluent ihre Fläche zeigen. Zwei Stile und beide Helligkeiten werden in G3 im Browser geprüft.
- **Mehrsprachigkeit:** Panels und Dashboards **deutsch** (Betriebssprache der Firma). Grafana hat in OSS keine Sprachumschaltung je
  Dashboard; wir liefern deshalb **eine** Fassung je Sprache der Firma (zunächst Deutsch) und lassen die Texte in einer Datei
  `grafana/i18n/de.json` stehen, aus der der Erzeugungsschritt die Titel einsetzt (Vorbereitung für Englisch, kein zweiter Satz
  Dashboards von Hand). Zahlen-/Zeitformat folgt dem Browser.

## 9. Einbindung als Widget, Leitstand, Folie, Terminal

Aufbauend auf dem Widget „Grafana“ (Zweig `grafana-widgets`):

- **Vorlagen-Galerie:** Jedes mitgelieferte Dashboard und **jedes einzelne Panel** wird zur Vorlage („Panel einzeln“ über
  `/d-solo/<uid>?panelId=<n>`). Die Galerie gruppiert nach Bereich, zeigt Vorschau und Beschreibung; „Einfügen“ legt ein
  Grafana-Widget mit `uid`, `panelId`, Zeitraum, Aktualisierung und `theme` an.
- **Rechtefrage beim Einfügen und beim Anzeigen:** Wer ein Widget **einfügt**, sieht in der Galerie nur Vorlagen, für die die
  Person das Anzeigerecht hat. **Beim Anzeigen** prüft das PDH **für die betrachtende Person** (nicht die einfügende):
  `statisticsProfiles(r)` muss das Profil des Widgets enthalten, sonst Hinweis „Für dich nicht freigegeben“ statt Rahmen. Ein
  Widget zeigt nie mehr, als die betrachtende Person in der Statistik sähe. Dashboard-Widgets gehören dem Ersteller, der
  Leitstand dem Leitstand-Recht – daraus entsteht **kein** zusätzliches Sichtrecht.
- **Folien/Terminal/Schoner:** Wie bisher: im Terminal als Rahmen (mit Anmeldung des Terminals und seinen Rechten), im Schoner
  **nie**. Wandbildschirme, die keine Person anmelden, zeigen nur Dashboards, die der Administrator ausdrücklich dafür
  freigibt (Verzeichnisspalte „für Anzeige ohne Anmeldung“, Profil `gesamt`, nie `personal`); vorher Rückfrage (Frage 3).
  Das **Grafana-Bild** (Entwurf Folien-Designer 5b) bleibt ein anderes Paket und nutzt dieselbe Freigabeliste.
- **Leitstand-Stationen** (`leitstand_grafana.go`) bleiben unverändert und nehmen die neuen Dashboards über das Verzeichnis auf.

## 10. Datenschutz

- **Standard: keine Personen in Dashboards.** Zeit und Anwesenheit nur **je Kostenstelle, Tätigkeit, Abteilung, Anlage und
  Tag**, nie je Name. Sichten enthalten **kein** `user_id`, keine Namen, keine Freitexte, keine Karten-IDs.
- **Kleine Gruppen:** Aggregate mit weniger als N Personen (Vorschlag N = 5) werden in den Sichten **unterdrückt** (leer), damit
  Einzelne nicht erkennbar sind (z. B. Abteilung mit 2 Personen).
- **Personenbezogene Auswertung** (z. B. Stunden je Person, Fehlzeiten, Qualifikationen) nur als eigenes Profil `personal`,
  hinter `statistics.personal`, **nicht** vor Einigung mit Betriebsrat/Datenschutz, mit Protokoll („wer sah welches Dashboard
  wann“ – Anmeldung beim Durchreichen) und Löschfrist. Eigene Entscheidung (Frage 4); Vorgabe: **nicht gebaut**.
- **Auskunft/Löschung:** Da nur Aggregate in Grafana liegen und keine eigene Kopie der Daten, ändert sich nichts an den
  Löschpflichten; die Sichten folgen den Basistabellen sofort.

## 11. Last und Leistung

- Dashboards fragen nur Sichten; schwere über materialisierte Sichten, stündlich. Aktualisierung der Wanddashboards
  nicht unter 30 s (Mindestwert in der Verzeichnisfestlegung; heute `validGrafanaRefresh` erlaubt jeden Wert).
- Anzahl gleichzeitiger Abfragen begrenzt (`maxOpenConns 5` je Datenquelle, Zeitlimit 15 s). Bei 25–40 Benutzern und
  Wandbildschirmen rechnen wir mit wenigen Abfragen je Minute und Datenquelle; Prüfung im Lasttest (Abschnitt 12).
- Die PDH-Datenbank trägt die Last auf dem **aktiven** Server; Grafana liest nie auf dem passiven.
- Ein Panel, das länger als das Zeitlimit braucht, zeigt Fehlertext statt zu hängen; das PDH meldet es im Server-Protokoll.

## 12. Teststrategie

- **Unit/Test ohne Datenbank:** Dashboard-JSON (Abschnitt 6), Erlaubnisliste der Durchreichung, Profilberechnung
  (`statisticsProfiles`) mit Tabelle aus Rolle/Abteilung/Stammabteilung/Bau, Seitenaufbau je Rahmen und Stil, Handbuch
  (`TestHelpCoversAllPages`, Kapitel „Statistik“), Rechte (`TestPermHierarchyCoversAllPermissions`), Bereichsliste gegen
  `navAreaDefs`.
- **Integration (frische Postgres):** Migrationen der Sichten **zweimal hintereinander**; je Sicht ein Test, dass die Rolle
  `pdh_gf_abt_*` **ausschließlich** Zeilen der eigenen Abteilung (und Unterabteilungen) sieht, **nie** Bau, **nie** Zeilen
  ohne Abteilung, **nicht** `public.*` (`permission denied`), `app_settings` nicht, auch nicht per `SET ROLE`, Funktion,
  Sicht-Umgehung (`search_path`), Quer-Join, `COPY`; Wirkung nach Umhängen einer Anlage in eine andere Abteilung.
- **Vergleichstest „Statistik gleich PDH-Liste“:** Zahl in der Sicht = Zahl der Datensätze, die die Person im PDH über
  `sightCond` sähe (außer den dokumentierten Ausnahmen, Abschnitt 4.2) – wie `TestInfraRecordsMatchAllowedIDs`.
- **Grafana-Versuch (nur auf dem Testverbund/Docker-Labor):** Container starten, Datenquelle und Dashboards lesen, Panel
  abfragen, Testbild; Organisation je Profil, Viewer kann weder Datenquelle wechseln noch SQL in `public` ausführen.
- **Browserprüfung:** Fiori/Fluent, hell/dunkel, 320/390/768/1024/1366 px, 120–160 %, Grafana aus (Hinweis), Grafana langsam
  (Zeitlimit), Terminal-Rahmen. Abnahme stößt der Anwender selbst an.
- **Last:** 40 gleichzeitige Betrachter plus 4 Wandbildschirme gegen den Testverbund (nie 202 ohne Freigabe).

## 13. Pakete, Aufwand, Reihenfolge

| Paket | Inhalt | Aufwand (Tage) | Abhängigkeit |
|---|---|---|---|
| **G1 Grundgerüst** | Schema `stat` mit ersten Sichten (Störungen, Tickets, Zeit nach Kostenstelle, Anlagen), Rolle/Datenquelle `gesamt`, Erlaubnisliste im Durchreicher, Erzeugungsschritt und Test der Dashboard-JSON, Bereichsrecht-Gerüst (`statistics.<bereich>`, Migration, Hierarchie), Verzeichnis-Erweiterung (Bereich, `uid`, Quelle), Prüfung Volume-Sicherung, Handbuch/Änderungsprotokoll, **Spike** Organisation je Profil | 6–8 | – |
| **G2 Dashboards je Bereich** | die Dashboards aus Abschnitt 5, in zwei Schritten (G2a Vorgänge/Wartung/Anlagen/Energie, G2b Material/Messmittel/Labor/Planung/System), Sichten und Tests je Dashboard | 8–12 | G1 |
| **G3 Einbettung** | Reiter „Statistik“ je Bereich, Hinweis ohne Grafana, Menüband, Stil (hell/dunkel, Fiori/Fluent), Vorlagen-Galerie für das Widget (Panel einzeln, Dashboard), Leitstand/Folie/Terminal, Schoner bleibt aus | 6–8 | G1, Zweig `grafana-widgets` |
| **G4 Abteilungsprofile** | Rollen/Datenquellen/Organisation je Abteilung, Neuberechnung bei Abteilungsänderung, Schalter `statistics.dept_scope`, Sicht-Tests (Abschnitt 12), Stammabteilung des Administrators | 8–10 | G1, G2; Entscheidung Frage 3 |
| **G5 Personal (optional)** | Profil `personal` mit Unterdrückung kleiner Gruppen und Protokoll | 4–6 | Freigabe Betriebsrat/Datenschutz |

Reihenfolge: G1 → G2a → G3 → G2b → G4 (G5 nur auf Wunsch). **Bis G4** bleibt die Statistik wie heute für Rollen
mit „überall“ (aber nur auf `stat.*`-Sichten, nicht mehr auf alle Tabellen – siehe Abschnitt 15, Frage 8); Abteilungsleiter
bekommen sie erst mit G4. Jedes Paket: Entwurf-Abgleich, `go vet`, `go test`, Integrationstests, Merge-Prüfung gegen `main`.

## 14. Risiken

| Risiko | Gegenmaßnahme |
|---|---|
| Einzelne Person sieht Zahlen fremder Abteilungen (Hauptgefahr) | Grenze in der Datenbankrolle, Sichten mit festem Filter, Tests am Rohdaten-Vergleich, Standard „nur überall“ bis G4 |
| Alte Dashboards/eigene Panels lesen weiter `public.*` | `pdh_grafana` (alt) bleibt bis zum Umstieg; danach `public` für die Datenquelle sperren, Hinweis „Eigene Dashboards umstellen“ (Frage 8) |
| Grafana-OSS kann Datenquellen nicht je Team sperren | Organisationen je Profil (Spike); Datenbank bleibt Grenze |
| Schemaänderung bricht still Panels | Sichten sind der Vertrag; Migrationstest prüft alle Panel-SQL gegen die Sichten |
| Grafana-Update bricht Provisionierung/Auth-Proxy | Image pinnen, Test nach Update, Rückfall |
| Personenbezug sickert über kleine Gruppen oder Namen | Unterdrückung kleiner Gruppen, keine Namen in Sichten, Freigabe |
| Verbund: beide Server erzeugen Profile | nur aktiver Server schreibt; Sperre wie bei den anderen Zusatzdiensten |
| Last auf der Produktivdatenbank | materialisierte Sichten, Zeitlimit, Aktualisierung ≥ 30 s |
| Arbeit „verteilt sich“ auf zwei Grafana-Wege (Widget-Zweig, dieser) | gemeinsame Verzeichnistabelle und gemeinsame Erlaubnisfunktion; Abgleich vor dem Merge (`git diff origin/main...HEAD`) |

## 15. Offene Fragen an den Anwender (mit Empfehlung)

1. **Welche Bereiche zuerst?** Empfehlung: **Vorgänge (Störungen, Wartung, Tickets), Anlagen (Energie, Messwerte) und
   „Betrieb gesamt“**; danach Material, Messmittel, Labor, Planung. Start und Design bekommen keine.
2. **Welche Kennzahlen sind dir wichtig?** Empfehlung zum Start: offene Störungen und Ø-Bearbeitungszeit, Stillstand je Anlage,
   Termintreue Wartung, Energieverbrauch je Messstelle, Lager unter Mindestbestand, Prüfmittel fällig. Bitte ergänzen/streichen.
3. **Wer sieht welche Dashboards?** Empfehlung: Abteilungsleitungen sehen die Dashboards **ihrer Abteilung**, Geschäftsleitung und
   Instandhaltungsleitung „gesamt“, Administratoren alles; Wandbildschirme nur ausdrücklich freigegebene (ohne Personen). Bis die
   Abteilungsprofile (G4) stehen, nur Rollen mit „überall“ wie heute.
4. **Personenbezogene Auswertungen ja oder nein?** Empfehlung: **nein** (nur Kostenstelle, Tätigkeit, Anlage, Abteilung; Gruppen unter 5
   werden ausgeblendet); Personenbezug nur nach Abstimmung mit Betriebsrat/Datenschutz als eigenes Paket G5.
5. **Darf Grafana eigene Benutzer haben oder nur Anmeldung über das PDH?** Empfehlung: **nur über das PDH**, alle Betrachter als
   Viewer, Editor nur für die Statistikverwaltung, Notfallzugang am Server bleibt; Rechte für „Admin“ in Grafana nur noch im Notfall.
6. **Bis zu welcher Detailtiefe: nur Kennzahlen oder frei erkundbar?** Empfehlung: **fertige Dashboards mit Filtern (Zeitraum, Abteilung,
   Anlage)**, kein freies SQL für Betrachter; „Explore“ und Panelbearbeitung nur für die Statistikverwaltung.
7. **Sollen Abteilungsleiter ein eigenes Stufenmodell bekommen (Recht je Abteilung) oder reicht „überall“?** Empfehlung: erst „überall“
   (G1–G3), Abteilungsrecht mit G4, hinter einem Schalter („nur melden“, dann „an“).
8. **Darf die Grafana-Datenquelle künftig nur noch die geprüften Sichten (`stat.*`) lesen, nicht mehr alle Tabellen?**
   Empfehlung: **ja**, nach einer Übergangszeit; bestehende eigene Dashboards werden vorher umgestellt oder behalten die
   alte Datenquelle „PDH (alt)“ nur für Administratoren.
9. **Sprache der Dashboards:** nur Deutsch (Empfehlung) oder gleich Deutsch/Englisch (doppelter Prüfaufwand)?
10. **Statistik-Reiter in jedem Bereich** (Empfehlung) oder **eine** Statistikseite mit Gruppen (billiger, aber weniger „je Bereich“)?

## 16. Kurzfassung für den Anwender

1. Heute gibt es in Grafana **ein** Dashboard („PDH Übersicht“); „Statistik“ ist ein Eintrag im Bereich Daten, ohne Aufteilung nach
   Bereichen, und wer es sehen darf, sieht **alle** Abteilungen.
2. Neu: je Bereich 1–2 fertige Dashboards (Störungen, Wartung, Energie, Lager, Messmittel, Labor, Zeit …), mit dem PDH mitgeliefert und
   bei jedem Update erneuert, als Reiter „Statistik“ im jeweiligen Bereich.
3. Die Daten kommen nicht mehr direkt aus allen Tabellen, sondern aus **geprüften Sichten** ohne Namen und Freitext.
4. Die **Abteilungsgrenze steckt in der Datenbank** (eine Leserolle je Sichtprofil), nicht in Grafana – ein Betrachter kann sie nicht umgehen.
5. Anmeldung bleibt allein über das PDH; in Grafana sind alle Betrachter „nur lesen“.
6. Jedes Dashboard und jedes einzelne Panel steht als Vorlage für Widgets in Dashboard, Leitstand und Folie bereit; der Schoner zeigt Grafana nie.
7. Ohne Grafana zeigt das PDH einen Hinweis und läuft ganz normal weiter.
8. Keine Personenauswertung ohne deine Freigabe und Klärung mit Betriebsrat/Datenschutz.
9. Pakete: G1 Grundgerüst (6–8 Tage), G2 Dashboards (8–12), G3 Einbettung (6–8), G4 Abteilungsprofile (8–10), G5 Personal nur auf Wunsch.
10. Bitte die zehn Fragen in Abschnitt 15 beantworten; Empfehlung steht jeweils dabei.
