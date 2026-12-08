# Betriebsmittel: Fuhrpark, Gebäude, Prüfpflichtiges mit Verknüpfung zur Infrastruktur (Entwurf, 08.12.2026)

Stand `main` 0.82.127, Branch `feature/betriebsmittel` (Arbeitsordner `D:/pdh-betriebsmittel`).
Versions- und Migrationsnummern werden erst beim Bau vergeben (gegen `origin/main` prüfen).
Bestandsberichte (Infrastruktur, Navigation, Wartung, Energie, Terminal) liegen dem Auftrag bei;
die Pfade unten stammen daraus und aus der Prüfung des Bauenden.

Kennzeichnung: **[Anwender]** = vom Anwender gesagt oder entschieden; **[Claude]** = vorläufige
Festlegung von Claude, vom Anwender zu bestätigen (gesammelt in Abschnitt 15).

## 1. Anlass (Wortlaut des Anwenders, 08.12.2026)

- „Wir benötigen auch noch wie Infrastruktur für Unseren Furpark, Stapler elektro und diesel,
  Radlader, Autos, LKW, anhänger, mit Wartungsintervalle, tüv .. usw fälligkeiten erzeugen einen
  Wartungsvorgang. Ebenso benötigen wir das für unserer Pneumatik anlagen Kompressoren,
  Druckbehälter, usw. Hydraulikanlagen Schläuche Prüfintervallen wechselturnus .... usw.
  Übergreifend mit Hallen und Infrastruckturbezug zum abwählen."
- „Ebenso ein Gebäudemanagement Hallen Tore Beleuchtung .... Brandmeldeanlagen ...."
- „vielleicht können wir das alles in einzelne Elemente in die Linke Seitenleiste setzen
  ( Furpark, Gebäude Prüfpflichtiges das auch mit verlinkung zu und aus der Infrastruktur, gebäude
  verlinkung zu Infrastruktur und zurück ... vorhandenes verwenden ...."
- „aber eben dies integration verlinken auf ein eigenes Feld zum erleichterten Pflege"
- „Weg A und Weg B verlinkung , Betriebstunden und Tankungen werden erfasst durch manuelle
  eintragung diese erzeugt dann täglich eine csv datei mit input daten für das Energiemanagement,
  Schläuche müssen erfasst werden mit verlinkung zum Anlagenstamm"
- „Verlinkungen herstellen und B ausführen nach der Vorstellung" (Vorstellung am 12.12.2026)
- „es währe klasse im Infrastruktur baum diese schon als Typ auswählen zu können allerdings dann
  erst im step B die Datensammlung und ausschläusung" (08.12.2026, **[Anwender]**)

## 2. Ziel und Warum

Fahrzeuge, Druckluft-/Hydrauliktechnik, Schläuche und Gebäudetechnik haben dieselben Bedürfnisse
wie Maschinen: Stammdaten, Fristen, Wartungsaufträge, Nachweise, Material, Vorgänge, Rechte je
Abteilung. Das PDH kann all das schon für `infrastructure`. Statt eines zweiten Systems sollen
diese Dinge **mit dem Vorhandenen** laufen: **im Infrastrukturbaum als Typ wählbar und dort
sichtbar**, zusätzlich in eigenen Bereichen der linken Leiste, und über ein **eigenes
Verknüpfungsfeld** mit Halle bzw. Maschine verbunden – in beide Richtungen sichtbar. Fristen sollen
Arbeit erzeugen (Wartungsauftrag), nicht nur erinnern. Handeinträge (Betriebsstunden, Tankungen)
sollen täglich als CSV ins Energiemanagement gehen.

## 3. Ziele, Nicht-Ziele, Anti-Ziele

**Ziele**
1. Neue Gerätearten (Fuhrpark, Druckgeräte/Hydraulik, Schläuche, Gebäudetechnik) im
   Infrastrukturbaum als Typ wählbar, mit allem, was eine Anlage heute kann.
2. Eigene Bereiche in der Bereichsleiste mit eigenem Baum je Bereich.
3. Verknüpfungsfeld „Standort / gehört zu" (Anlagen-Auswahl) zur leichten Pflege; Gegenrichtung
   als Liste an Halle/Maschine.
4. Fällige Prüfpflicht erzeugt einen Wartungsauftrag (genau einen).
5. Schlauchliste an der Maschine mit Sammelanlage.
6. Handeintrag Betriebsstunden und Tankungen → Messstellenwert → täglicher Efficio-CSV.
7. Datenmodell so, dass Schritt B (eigenes Verzeichnis „Betriebsmittel", Ausblenden, eigene
   Datensammlung) später ohne Umbau der Verknüpfungen darauf aufsetzt.

**Nicht-Ziele (jetzt)**
- Schritt B (Abschnitt 14a, nach dem 12.12.2026, **[Anwender]**), insbesondere Ausblenden der
  neuen Typen im Normalbaum und eigene Datenerfassung.
- Wartung nach Betriebsstunden („alle 500 h") – später **[Claude]**.
- Fahrtenbuch, Kraftstoffkarten-Import, Fahrerverwaltung, Kfz-Steuer/Versicherung als Buchhaltung.
- Eingabe in der Flutter-App (eigenes Repository, eigenes Paket).

**Anti-Ziele**
- **Nichts doppelt bauen:** keine zweite Wartungsplanung, keine zweite Prüffrist-Logik, kein
  zweiter Export, keine zweite Rechteprüfung, kein zweiter Baum-Baustein.
- Kein Missbrauch von `parent_id` für „gehört zu" über Bäume hinweg (ein Stapler steht im Baum
  *und* an einer Halle).
- Der **klassische Rahmen bleibt nutzbar** und sieht unverändert aus (`TestClassicTopbarUnchanged`,
  Goldens); neue Seiten erscheinen dort über `navDefs` als normale Menüeinträge.
- Keine Rechte am Datensatz mit `hasPerm`, wo `hasPermRec` gilt (Abteilung zählt immer).
- Keine festen Farben, keine Inline-Skripte in `base.gohtml`.

## 4. Ansätze und Entscheidung

**Weg A – Geräte sind Anlagen.** Neue Werte im Enum `infra_type`, im Infrastrukturbaum wählbar und
sichtbar, eigene Bereiche mit nach Typgruppe gefiltertem Baum; alles Vorhandene (Wartungspläne,
`infra_obligations`, Feldsätze, Reiter „Vorgänge", Material, Strg+K, Rechte je Abteilung,
Messstellen) gilt sofort. Verknüpfung über eine neue, allgemeine Verknüpfungstabelle.
+ schnell, fast alles vorhanden, bis zur Vorstellung zeigbar.
− Enum-Werte nicht rückbaubar; Typlisten an 7 Stellen.

**Weg B – eigenes Verzeichnis „Betriebsmittel"** neben der Infrastruktur (eigene Tabelle, eigene
Detailseite, eigene Typen ohne Enum).
+ saubere Trennung, freie Typen.
− Wartung, Prüfpflichten, Messstellen, Material, Vorgänge hängen heute alle an
  `infrastructure_id` – alles müsste einen zweiten Anker bekommen.

**Entscheidung [Anwender]:** A jetzt (Typen im Infrastrukturbaum, Verknüpfungsfeld), Schritt B nach
dem 12.12.2026 (Abschnitt 14a).
**Wie A auf B vorbereitet [Claude]:** (1) Die Verknüpfungstabelle führt Art und Kennung beider Enden
(5.2). (2) Die Zuordnung „Typ → Bereich" steht an **einer** Stelle im Code (`infraTypeGroups`), die B
später durch eine Tabelle ersetzt. (3) Bereichsseiten lesen ihren Baum über einen Anbieter
(`equipTreeFor(group)`), den B austauscht.

## 5. Datenmodell

### 5.1 Neue Anlagentypen

Muster `migrations/118_drying_chamber.up.sql:10` (`ALTER TYPE infra_type ADD VALUE IF NOT EXISTS`,
in eigener Migration vor jeder Nutzung). Vorschlag **[Claude]** – wenige, grobe Typen; die
Feinheit (Elektro-/Dieselstapler, Radlader, Pkw …) kommt über Feldsätze (`auto_match` auf den
Typ, `internal/web/fieldsets.go:31`) und ein Feld „Fahrzeugart":

| Typgruppe (Bereich) | Neue Typen | Beispiele |
|---|---|---|
| Fuhrpark | `vehicle`, `trailer` | Stapler elektro/diesel, Radlader, Pkw, Lkw / Anhänger |
| Druckgeräte & Hydraulik | `pressure_device`, `hydraulic_unit`, `hose` | Kompressor, Druckbehälter, Trockner / Hydraulikaggregat / Schlauchleitung |
| Gebäude | `building_part`, `building_system` | Halle (bestehend `building`), Tor / Beleuchtung, Brandmeldeanlage, Sprinkler, Heizung |
| Ordner | `group` | Sammelknoten wie „Fuhrpark" (siehe unten) |

`building` bleibt wie es ist; Hallen sind heute schon Anlagen vom Typ `building`.

**Neu: Typ `group` (Ordner) [Claude].** Fahrzeuge stehen unter einem Knoten (z. B. „Fuhrpark") in
der Abteilung, die der Anwender wählt. Dafür ein schlichter Typ `group` ohne eigene Fristen- und
Messlogik; der Anwender legt den Knoten dort an, wo er ihn haben will.

**Sichtbarkeit [Anwender 08.12.2026]:** Die neuen Typen sind im Infrastrukturbaum wählbar und
**bleiben dort sichtbar**. Ausblenden im Normalbaum gehört zu Schritt B (14a).

**Abteilung [Claude]:** Geräte stehen im Baum, wo der Anwender sie einhängt, und erben die
Abteilung ihres Elternknotens wie jede Anlage (`infrastructure_department`). Keine eigene
Abteilungslogik.

Echte Typlisten, in jedem neuen Typ einzutragen (Bestand, Prüfung des Bauenden):
`internal/core/infrastructure/infrastructure.go:19-26`, `internal/core/infrastructure/bulk.go:30-36`
(`validInfraType`), `internal/web/infra_web.go:92-98` (`infraTypes`, Sortrang), `partners.go:412`
(`infraTypeLabels`), `icons.go:55` (`infra.<typ>`), `record_symbols.go:111`, `work_tree.go:120`
(`workTreeKept`). Keine Typlisten sind `asset_info.go`, `plant_watch.go`, `api_guard.go`,
`mcp_fieldsets.go`. **[Claude]** Im selben Paket die doppelte Liste `infraTypeLabels` auf
`infraTypes` zurückführen und einen Test „jeder Enum-Wert steht in allen Listen" ergänzen (liest
Enum aus den Migrationen). Farben der neuen Typen über Tokens, nicht `rgba` (`infra_web.go:93-97`).

**Anlegen:** Neue Geräte entstehen über das **vorhandene Infrastruktur-Anlegeformular** mit
vorbelegtem Typ (Verweis im Menüband und im Schnellstart des Bereichs), **nicht** über den
Assistenten „Neu anlegen" – der kennt nur Vorgänge (`palette.go:31-36`).

**Typgruppe:** neue Go-Tabelle `infraTypeGroups` (Typ → `machines|fleet|pressure|building`),
Vorgabe `machines`. Daraus: welcher Bereich den Typ zeigt (in Schritt B auch, ob der Normalbaum
ihn ausblendet).

### 5.2 Verknüpfungstabelle (allgemein, für A und B)

```
asset_links
  id            UUID  DEFAULT pdh_uuid_v7()
  from_kind     TEXT  NOT NULL  -- 'infrastructure' (später 'equipment' bei Schritt B)
  from_id       UUID  NOT NULL  -- das Gerät (Stapler, Schlauch, Tor …)
  to_kind       TEXT  NOT NULL  -- 'infrastructure'
  to_id         UUID  NOT NULL  -- Halle, Maschine, Kompressorstation …
  role          TEXT  NOT NULL  -- 'located_at' (Standort) | 'part_of' (gehört zu) | 'supplies' (versorgt)
  note          TEXT
  position      TEXT            -- z. B. „Zylinder links, Anschluss A" (Schläuche)
  created_at/created_by, updated_at/updated_by
  UNIQUE (from_kind, from_id, role, to_kind, to_id)
  CHECK  (from_kind, from_id) <> (to_kind, to_id)
```

- Keine Fremdschlüssel auf `infrastructure` wegen der Art-Spalte **[Claude]**; stattdessen ein
  Auslöser, der beim Löschen einer Anlage ihre Verknüpfungen entfernt (beide Enden), und eine
  Prüfung beim Speichern („Ziel existiert, Art bekannt"). Mit Schritt B kommt eine neue Art
  hinzu, ohne Tabellenumbau.
- **Standort** (`located_at`) höchstens einmal je Gerät (Teil-Unique-Index auf `from_*` mit
  `role='located_at'`); `part_of` und `supplies` dürfen mehrfach.
- **Kreise [Claude]:** nur innerhalb der Rolle `part_of` verboten (Prüfung beim Speichern, Tiefe 50
  wie `infrastructure_department`); über Rollen hinweg sind Kreise erlaubt (Kompressor `supplies`
  Maschine, Maschine `located_at` Halle).
- Abteilung: Die Verknüpfung erbt **keine** Abteilung; jedes Ende behält seine eigene. Sichtbar ist
  eine Verknüpfung nur, wenn man **beide** Enden sehen darf; sonst „Anlage einer anderen
  Abteilung" ohne Namen (wie Lager seit 0.82.100). **Auch in der Historie** der Verknüpfung nie den
  Namen eines für die Person nicht sichtbaren Endes zeigen (Muster 0.82.106).
- **Inaktive oder zum Löschen vorgemerkte Ziele** werden in der Anzeige ausgefiltert (Löschen über
  `record_state.go`).

### 5.3 Schläuche

Schläuche sind Anlagen vom Typ `hose` (damit Prüfpflicht, Wechsel als Wartung, Etikett/QR,
Material, Vorgänge mitkommen) **[Claude]**. Fachdaten über einen mitgelieferten Feldsatz
„Schlauchleitung" (`auto_match` auf `hose`): Nennweite, Länge, Betriebsdruck, Medium,
Herstelldatum, Einbaudatum, Hersteller-/Chargennummer, Wechselturnus (Monate).

**Baumlage [Claude]:** Der Schlauch hängt **im Baum unter seiner Maschine** (`parent_id`); es gibt
**keinen Sammelknoten**. Der Baum drückt die Zugehörigkeit damit schon aus, die Rolle `part_of`
entfällt für diesen Fall. Nur wenn ein Schlauch ausnahmsweise **anderswo im Baum** steht (z. B.
Lagerschlauch, Ersatz unter einer Halle), kann der Anwender zusätzlich `part_of` zur Maschine mit
`position` setzen. Die Schlauchliste an der Maschine (Abschnitt 9) liest beides: Kinder vom Typ
`hose` und `part_of`-Verknüpfungen.

Fristen: Sichtprüfung (z. B. jährlich, DGUV/BetrSichV) als Prüfpflicht `inspection`;
Austausch (Wechselturnus, z. B. 6 Jahre) als Prüfpflicht neuer Art `replacement` **[Claude]**.
Die Art braucht eine **Migration**, die den CHECK `infra_obligations_kind_check`
(`migrations/254_infra_obligation_kinds.up.sql:41-42`) ersetzt, zusätzlich zu `obligationKindDefs`
(`infra_obligations.go:62`). Beim Erledigen von `replacement` legt der Assistent optional einen
Nachfolge-Schlauch an (Kopie der Stammdaten, alter Schlauch inaktiv, gleicher Elternknoten).

### 5.4 Handeinträge (Betriebsstunden, Tankungen)

Nach dem Muster „Berechnete Werte" (`modules/calc`, `migrations/211_calc_values.up.sql:8-12`):

- Eingebaute Verbindung `import_export_connections.kind = 'manual'` (eine Zeile per Migration,
  eindeutiger Index), Beschriftung „Handeingabe", nicht unter „Neue Verbindung"
  (`connection_detail.go:216`, `import_export.go:139,203`).
- Je Gerät und Größe eine `import_mappings`-Zeile (`source_ref 'manual:'||uuid`, Anlage = Gerät)
  und eine Messstelle (`energie.Store.Save`): Betriebsstunden als `counter` (Einheit h),
  Tankung als `consumption` (Einheit l, Kraftstoffart aus dem Feldsatz; Strom für E-Stapler optional
  kWh). Angelegt per Knopf „Erfassung einrichten" am Gerät, nicht stillschweigend.
- Neue Tabelle `manual_entries` (Protokoll, wird nicht vom Sampler aufgeräumt):
  `id` (UUIDv7), `mapping_id`, `infrastructure_id`, `value`, `measured_at` (vom Erfasser, Vorgabe
  jetzt), `entered_at`, `entered_by`, `source` (`web|terminal|app`), `note`, `request_id`
  (Einmal-Kennung), `voided_at/_by/_reason` (Storno statt Löschen).
- **Schreiben [Claude]:** Normale Einträge über `storeMappingValue` (`web/mapping_value.go:10`; setzt
  `last_received_at=NOW()`). Für Nachträge eine **zweite**, im Wächter `TestMappingValueSingleWriter`
  ausdrücklich zugelassene Funktion `storeManualValueAt` mit Zeitpunkt; der Wächter wird um genau
  diese zwei Aufrufer erweitert.
- **Plausibilität [Claude]:** Betriebsstunden dürfen nicht fallen (außer Storno/Zählertausch mit
  Grund) und nicht unrealistisch springen (mehr als 24 h je Kalendertag seit letztem Eintrag →
  Rückfrage); Tankung > 0 und ≤ Obergrenze (Tankinhalt), sonst Rückfrage. Grenzen und
  Erfassungsstammdaten liegen **als Einstellung der Messstelle**, **nicht** in Feldsätzen
  (Feldsatzwerte an Anlagen darf jeder Angemeldete ändern, `fieldsets.go:39`).

**Frische-Problem (Bericht Energie, `sampler.go:344`):** Der Sampler legt nur Minutenwerte ab,
wenn die letzte Lesung jünger als `StaleMinutes` (max. 24 h, global) ist. Ein wöchentlich
eingetragener Zählerstand wäre „veraltet", der Export meldete „fehlt".
**Festlegung [Claude]:** Messstellen aus Handeingabe bekommen die Eigenschaft „Haltewert" (Zähler:
letzter Stand gilt ohne Frist bis zum nächsten Eintrag; Verbrauch: ohne Eintrag kein Wert, wie
heute). Umsetzung als Spalte an `energy_meters` (z. B. `hold_last BOOLEAN`), vom Sampler beachtet.
**Nachträge in die Vergangenheit** (`measured_at` < jetzt − 10 min) schreiben nicht über den
Minutentakt, sondern über `storeManualValueAt` direkt den Wert der betroffenen Minute und stoßen die
vorhandene Neurechnung (`recalc.go`/`rebuild.go`, 0.82.54) für den Tag an; schon zugestellte
Efficio-Dateien bleiben und werden gelistet (Bestand). Grenze: Nachtrag bis 7 Tage mit
Erfassungsrecht, älter nur mit `energy.admin` **[Claude]**.

## 6. Bereiche in der linken Leiste

Heute 9 feste Bereiche (`nav_areas.go:23-36`), `maxNavAreas = 12` (`nav_assignment.go:23`). Mit
drei neuen Bereichen ist die Grenze **voll**; ein weiterer Bereich ist danach nur mit Anhebung der
Grenze möglich. `sanitizeNavAssignment` (`nav_assignment.go:121-195`) hängt neue Bereiche **hinten**
an die gespeicherte Reihenfolge an – im Plan berücksichtigen (Firmenvorgabe: Platz nach „Anlagen"
beim Einspielen setzen). Vorschlag **[Claude]**: drei neue Bereiche:

1. **Fuhrpark** – Baum aller Anlagen der Gruppe `fleet` (und des Ordnerknotens); Seiten: Fuhrpark
   (Baum + Detail), Fristen Fuhrpark (Liste aller Prüfpflichten der Gruppe), Betriebsstunden &
   Tankungen (Liste der Handeinträge, Erfassen).
2. **Gebäude** – Baum: Hallen (`building`) mit Gebäudeteilen/-technik darunter; Seiten: Gebäude
   (Baum + Detail), Fristen Gebäude (Brandmelde-, Tor-, Blitzschutzprüfungen …).
3. **Prüfpflichtiges** – Druckgeräte & Hydraulik **gehören hierher**: Baum der Gruppe `pressure`
   (Kompressoren, Druckbehälter, Hydraulikaggregate, Schläuche) plus eine **übergreifende
   Fristenliste** der Prüfpflichten aller Anlagen (auch Maschinen, Fuhrpark, Gebäude), filterbar
   nach Bereich, Halle, Abteilung, Art, Fälligkeit. Begründung: Der Anwender nennt „Prüfpflichtiges"
   als eigenes Element; ein vierter Bereich würde die Grenze von 12 überschreiten.

Bauweise je Bereich:
- Einträge in `navDefs` (`nav.go:62-145`, eigene `Page`-Kennungen aus `[a-z-]+`, z. B.
  `fleet`, `fleet-deadlines`, `fleet-entries`, `buildings`, `buildings-deadlines`, `obligations`,
  `pressure`), neue Bereiche in `navAreaDefs` mit Symbol und Label, `quickDefaults`
  (`quickstart.go:35`), `areaSettings` (`ribbon.go:242`), `pageTemplateOf`: **Baum-Seiten
  `tplBaum`, Fristen- und Eintragslisten `tplListe`, Erfassungsseite `tplAktion`**. Alle Routen
  ins Register (`TestDetailPrintRoutesRegistered`, `TestEveryPageExactlyOneTemplate`). Test
  `TestNavAreasCoverAllDefs` (`nav_areas_test.go:36`, 9 → 12) anpassen.
- Baum über `assembleTree`/`treeView` (`tree_frame.go:15-136`) nach dem Muster Lager
  (`stock_frame.go:38`, `attachStockTree`): neue Anbindung `attachEquipTree(group)`, Menüband-Gruppen
  in eigener `equip_ribbon.go`. Klick auf ein Gerät klappt die Kurzansicht auf (Muster
  `work_brief.go`), Doppelklick öffnet die vorhandene Detailseite `/infrastructure/{id}` (keine
  neue Detailseite).
- Ziehen/Umhängen wie im Infrastrukturbaum (`data-tree-move`, `treeMoveMu`), Rechte am Knoten und
  am Ziel.
- **Der Infrastrukturbaum bleibt unverändert** und zeigt die neuen Typen mit **[Anwender]**.
  Ausblenden, „Alle Typen zeigen"-Schalter, Filter an der Schnittstelle und Picker-Gruppen gehören
  zu Schritt B (14a). Damit entfallen jetzt fehlende Elternknoten durch Ausblenden.

## 7. Verknüpfung in beide Richtungen

**Pflege am Gerät** (Wunsch „eigenes Feld zum erleichterten Pflegen"): im Reiter „Stammdaten"
der Detailseite (`infra_detail.gohtml`) ein Block „Standort und Zugehörigkeit", **nur mit
`CanEditInfra`** sichtbar; Leser sehen die Verknüpfung im Reiter „Verknüpfungen".
- „Standort" = Anlagen-Picker (eine Halle/Anlage, Rolle `located_at`),
- „Gehört zu" = Liste von Picker-Zeilen mit Position (Rolle `part_of`), „+ hinzufügen",
- „Versorgt" (nur Druckgeräte, Rolle `supplies`, z. B. Kompressor → Maschinen).
Gespeichert über eigene Route `POST /infrastructure/{id}/links` (nicht in `InfraUpdate`
vermischt), in einer Transaktion, Historie an beiden Enden („Standort: Halle 3 → Halle 5").
Recht: `infrastructure.edit` am Gerät **und** Ansichtsrecht am Ziel (`hasPermRec`). Muster
`data-initial` für „geändert?". Route über `mirrorGate`, `gateRules` und `hasPermRec`.

**Anzeige am Ziel (Rückrichtung):** neue Gruppe im vorhandenen Reiter „Verknüpfungen"
(`record_links.go:314-356`, `linkGroup`-Funktionen ~463/501/524) – „Zugeordnete Betriebsmittel":
Fahrzeuge am Standort, Schläuche der Maschine (mit Position und nächster Frist), versorgende
Druckgeräte; je Zeile Typ-Symbol, Name, Bereich, nächste Fälligkeit, Link. Kein neuer Reiter
**[Claude]**; zusätzlich eine Zahl am Reiter. Am Gerät zeigt derselbe Reiter die Gegenseite
(„Steht in", „Gehört zu").

**Reiter je Typgruppe [Claude]:** Bei Fahrzeugen, Schläuchen und Gebäudetechnik werden die Reiter
Meldetexte, Rüsttasten und Stillstandsgründe ausgeblendet (sie gelten für Maschinen).

**Übergreifend „mit Hallen- und Infrastrukturbezug zum Abwählen":** alle Fristen- und
Gerätelisten der neuen Bereiche haben Filter „Halle/Standort" und „Gehört zu Anlage" (über
`asset_links`, mit Unteranlagen des Ziels); Filter abwählbar = alle.

## 8. Prüfpflicht erzeugt Wartungsauftrag

Heute erinnert `runObligationReminders` nur per System-Chat. Neu:

- **Erzeuger [Claude]:** im Prüfpflicht-Lauf `StartObligationReminders`/`runObligationReminders`
  (`internal/web/infra_obligations.go:655-680`, alle 6 h, `maintSkip`, nur ohne Spiegel) – **nicht**
  in `maintenance/schedule.go`. Anlagen im Bau werden übersprungen.
- `maintenance_tasks.obligation_id UUID NULL REFERENCES infra_obligations(id) ON DELETE SET NULL`
  ist zugleich die **Herkunft** (keine `origin`-Spalte an `maintenance_tasks`), plus Teil-Unique-Index
  auf `obligation_id` für offene Status (offen, in Arbeit, wartet) → nie zwei offene Aufträge je
  Pflicht.
- Je Prüfpflicht Schalter „Wartungsauftrag erzeugen" (Spalte an `infra_obligations`), Vorgabe
  **an** für neue Pflichten an Geräten der neuen Typen, **aus** für bestehende Pflichten
  (kein Verhaltenswechsel nach dem Update) **[Claude]**.
- **Aufträge entstehen nur aus den Arten `inspection` und `replacement`:** Auftragstyp bei
  `inspection` = Inspektion, bei `replacement` = vorbeugend (`preventive`). Fällig ist eine Pflicht,
  wenn `next_due − remind_days ≤ heute` (`obligationDueCond`; Anlage aktiv, nicht im Bau, nicht
  `superseded`). Anlegen über `Repository.CreateTask` (`repo_tasks.go:152`), das eine
  **Transaktion** und `obligation_id` braucht (Titel „Prüfung: <Titel>", Anlage, geplant für
  `next_due`, zuständig `responsible_to`). Tagesgrenzen über `localDate`.
- Benachrichtigung: Ist der Schalter an, ersetzt die Auftragsnachricht die Vorlauf-Erinnerung
  (`reminded_due` wird gesetzt), die Überfälligkeits-Erinnerung bleibt – keine Doppelnachricht.
- **Abschluss:** Beim Fertigstellen eines Auftrags mit `obligation_id` fragt der Assistent
  „Ergebnis der Prüfung" (in Ordnung / Mängel, Notiz, Anhänge). Dazu wird aus
  `InfraObligationDoneWeb` (`:495-600`) eine **gemeinsame Funktion ohne `http.Request`**
  herausgelöst (tx, Pflicht-ID, erledigt am, Ergebnis, Notiz, Benutzer); sie schreibt den Nachweis in
  `infra_obligation_log` und setzt `last_done`/`next_due` in derselben Transaktion. Der Nachweis
  **verweist auf den Auftrag**, keine Dateikopie. Mängel → Vorschlag „Ticket anlegen". Wird die
  Pflicht direkt erledigt, schließt sie einen offenen Auftrag mit (Status „erledigt durch
  Nachweis").
- Fristen „zum Monatsende" (TÜV): **[Claude]** jetzt nur Option „Fälligkeit zum Monatsende"
  ergänzen, weitere Einheiten später.

Die Pflicht bleibt die Quelle der Frist; kein zusätzlicher `maintenance_plans`-Eintrag.

**Übergreifende Fristenliste:** zeigt die Arten `inspection`, `risk_assessment`, `replacement`; je
Zeile Rechteprüfung mit `obligationRightsFrom` (z. B. verlangt Cybersecurity `infrastructure.cyber`).

## 9. Schlauchliste an der Maschine

- Im Reiter „Verknüpfungen" der Maschine die Gruppe „Schläuche" als Tabelle: Position, Kennung,
  Nennweite/Druck, eingebaut, nächste Prüfung, nächster Wechsel, Ampel (Kinder vom Typ `hose` und
  `part_of`, siehe 5.3).
- **Sammelanlage** (Knopf „Schläuche erfassen" an der Maschine und im Bereich Prüfpflichtiges):
  Tabelle zum Ausfüllen (je Zeile Position, Nennweite, Länge, Druck, Medium, Herstell-/Einbaudatum),
  Vorlagen für Fristen (Sichtprüfung 12 Monate, Wechsel 72 Monate, beides änderbar). Speichern in
  **einer** Transaktion: je Zeile Anlage `hose` unter der Maschine, Feldsatzwerte, zwei
  Prüfpflichten. Einmal-Kennung (`request_once`).
- Etiketten: vorhandener Etikettendruck (`asset-labels`) für die neu angelegten Schläuche anbieten.
- Wechsel: Erledigen der Pflicht `replacement` → „Neuer Schlauch eingebaut?" → Nachfolger (5.3).

## 10. Betriebsstunden und Tankungen erfassen → täglicher CSV

- **PDH-Seite** „Betriebsstunden & Tankungen" als **Aktion-Seite** (`tplAktion`, Muster „Material
  buchen", `material_book.go`, eigenes Skript `web/static/ui/pdh-entries.js`): Gerät wählen (Picker,
  Scan QR), Art, Wert, Zeitpunkt (Vorgabe jetzt), Notiz; zeigt letzten Stand und Plausibilitätshinweis.
  Auch als Taste „Eintragen" im Menüband der Fuhrpark-Kurzansicht.
- **Liste** der Einträge (`tplListe`, Baustein Liste, `list_block.go`: Zeitraum, Gruppen nach
  Standort, CSV, Drucken), Storno mit Grund.
- **Täglicher CSV [Claude]:** vorhandener Efficio-Export (`energie/exporter.go`), eigene Verbindung
  „Fuhrpark" mit Filter `InfraIDs`/`MeterKeys` auf die Handeingabe-Messstellen, Modus `end` für
  Betriebsstunden, Verbrauch als Summe – kein neuer Exporter. Der Export-Modus gilt **je
  Verbindung** (`energie/exporter.go:48`, `interval.go`); das Standardraster 1 min ergäbe 1440 Zeilen je
  Messstelle und Tag. **Vorschlag: Raster 1 Tag für die Verbindung „Fuhrpark"** (entschieden, Abschnitt 16 c).
  Messstellen-Key nach Konvention `<Kurzname>-BH` / `<Kurzname>-TANK` (änderbar, `validKey`).
- **Terminal [Claude]:** neuer Schalter `fn_eintrag` (nur PDH, Muster `fn_material`,
  `terminalFnDefs` in `terminal_functions.go:38-50`) **mit Migration** (`fn_eintrag`,
  `fn_eintrag_at` nach Muster Migration 240); Kachel öffnet die PDH-Seite; ohne Karte bucht der
  Systembenutzer nur mit Schalter und Recht, in der Kartensitzung die Person (`systemBookOK`-Muster);
  `entered_by` immer die Person, sonst Hinweis „am Terminal ohne Karte".
- **App:** Server-Route `POST /api/app/v1/assets/{id}/readings` hinter `AppAuth`+`AppWrite`
  (`X-PDH-Once`) kann vorbereitet werden; die App-Oberfläche ist ein eigenes Paket im Repository
  `pdh-app` **[Claude]**.
- Alle neuen POST-Routen über `mirrorGate`, `gateRules` und `hasPermRec`; Wartungssperre beachten.

## 11. Rechte

„Alles neu Hinzugefügte braucht ein Recht" (AGENTS.md). Vorschlag **[Claude]**:

| Recht | Wofür |
|---|---|
| `fleet.view`, `fleet.edit`, `fleet.admin` | Bereich Fuhrpark: Seiten sehen, bearbeiten, endgültig löschen |
| `fleet.entry` | Betriebsstunden/Tankungen erfassen (Fahrer, ohne Bearbeiten-Recht) |
| `buildings.view`, `buildings.edit`, `buildings.admin` | Bereich Gebäude |
| `obligations.view`, `obligations.admin` | Bereich Prüfpflichtiges: übergreifende Fristenliste, Druckgeräte-Baum; `.admin` = Bereichsadministrator |

- **Geltung [entschieden, Abschnitt 16 b]:** `fleet.*`, `buildings.*`, `obligations.*` gelten **nur für die
  Bereichsseiten und die Handeingabe**. Die Rechte an der einzelnen Anlage bleiben
  `infrastructure.*` (Detailseite, Verknüpfungen, Prüfpflichten); es gibt keinen Umbau aller
  Prüfstellen. Echte Datensatzrechte nach Typgruppe wären ein späteres Paket.
- Alle mit Abteilungsebene (`role_permissions.department_id`); am Datensatz `hasPermRec`.
  Prüfpflichten behalten ihre Rechte (`infrastructure.obligations`, `infra_obligation_rights.go:37`).
- Gate-Regeln (`perm_gate.go`) für die neuen Routen, `areaAdminPerm` um die drei `.admin` ergänzen;
  endgültig löschen eines Geräts verlangt weiter `infrastructure.admin`.
- Migration nach Muster 254 (`254_infra_obligation_kinds.up.sql:45-56`): Rollen mit
  `infrastructure.view` bekommen die `.view`-Rechte, mit `infrastructure.edit` die `.edit`-Rechte
  und `fleet.entry`, mit `infrastructure.admin` die `.admin`-Rechte – jeweils mit derselben
  `department_id`. Rolle `terminal`: `fleet.entry`. Kategorie neu in `permCategoryOrder`
  (`rbac_guard.go:71`): „Fuhrpark", „Gebäude", „Prüfpflichtiges".
- Handeingabe-Verbindung und Messstellen: Einrichten mit `energy.edit` **oder** `fleet.edit` am
  Gerät; Erfassen nur `fleet.entry` am Gerät (nicht `energy.edit`).
- Weitergeben nur, was man hat (`mayGrant`/`mayGrantIn`). Handbuch „Administration" und
  `### Sicherheit` im Änderungsprotokoll mitpflegen.

## 12. Handbuch, Hilfe, Änderungsprotokoll

- Neue Kapitel in `web/templates/help.gohtml` (je Bereich eins: „Fuhrpark", „Gebäude",
  „Prüfpflichtiges und Schläuche", dazu „Betriebsstunden und Tankungen") mit `data-pages` aller
  neuen Kennungen, Einträge in `helpChapterIDs` (`help.go:50`), Bildschirmfoto-Bereiche,
  Skizzen in `widgets/help_figures.gohtml` (Baum + Verknüpfungsfeld). „So geht's"-Schritte:
  Fahrzeug anlegen und Halle zuordnen; TÜV-Frist mit Auftrag; Schläuche einer Presse erfassen;
  Tankung eintragen; CSV fürs Energiemanagement einrichten.
- Kapitel „Anlagen" (neue Typen, Verknüpfungen), „Wartung" (Aufträge aus Prüfpflichten),
  „Administration" (neue Rechte), „Energiemanagement" (Handeingabe, Haltewert) anpassen.
- `CHANGELOG.md` je Teilpaket (`### Neu`, `### Sicherheit` für die Rechte), `VERSION` als nächste
  Korrekturversion.

## 13. Oberfläche und Tests

- Neuer Rahmen: Bereiche, Baum, Kurzansicht, Menüband (Start | Bänder des Bereichs | Ansicht |
  Einstellungen | Hilfe), graue Tasten mit Grund (`Why`), Assistenten „Neu anlegen" und
  „Fertigstellen" vorhanden (`TestFrameHasWizards`). „Neu anlegen" bleibt Vorgängen vorbehalten;
  neue Geräte über das Anlegeformular (5.1), „Schläuche erfassen" als Menübandtaste.
- Klassischer Rahmen: neue Menüeinträge in einer neuen Gruppe „Betriebsmittel" (`navDefaultGroups`),
  Detailseite und Reiter wie heute; Goldens bleiben gleich (`TestClassicTopbarUnchanged`).
- Fiori/Fluent, hell/dunkel, nur Werte aus `tokens.css`; Prüfung bei 320, 390, 768, 1024, 1366 px
  und 120–160 %.
- **Testliste:** `TestNavAreasCoverAllDefs` (9→12), `TestInfraTreeRawCallers`,
  `TestMappingValueSingleWriter`, `TestHelpCoversAllPages`/`TestHelpChaptersMatch`,
  `TestClassicTopbarUnchanged` + Goldens, `TestFrameHasWizards`, `TestEveryPageExactlyOneTemplate`,
  `migrations/checksums.txt` (`PDH_MIGRATIONS_APPEND=1`), Enum-Vollständigkeit, Integrationstest
  „höchstens ein offener Auftrag je Pflicht" mit Wettlauf zweier Läufe.

## 14. Teilpakete und Reihenfolge

Jedes Teilpaket mit eigener Korrekturversion, Schlussprüfung (Claude + Codex) und Testverbund.

1. **Typen und Verknüpfung** *(vor dem 12.12.)*: neue Enum-Werte samt `group`, Typgruppen, alle
   Typlisten mit Vollständigkeits-Test, mitgelieferte Feldsätze (Fahrzeug, Druckgerät,
   Schlauchleitung, Brandmeldeanlage), Tabelle `asset_links`, Block „Standort und Zugehörigkeit",
   Gruppe „Zugeordnete Betriebsmittel" im Reiter „Verknüpfungen". Typen im Infrastrukturbaum
   sichtbar.
2. **Prüfpflicht → Auftrag** *(wenn möglich vor dem 12.12.)*: Erzeuger im Prüfpflicht-Lauf,
   `obligation_id`, Nachweis beim Fertigstellen, Art `replacement` samt Migration, Schlauchliste mit
   Sammelanlage und Nachfolger.
3. **Bereiche, Fristenliste, Rechte:** Fuhrpark, Gebäude, Prüfpflichtiges mit Baum, Kurzansicht,
   übergreifender Fristenliste; Rechte samt Migration; Handbuch.
4. **Handeingabe, Fuhrpark-Export, Terminal:** Handeingabe-Verbindung, `manual_entries`, Haltewert,
   Nachträge, Seite und Liste, Efficio-Verbindung „Fuhrpark", Terminal-Schalter `fn_eintrag`.
5. **Schritt B** (14a), danach Betriebsstunden als Wartungsauslöser („alle 500 h"), Fälligkeit in
   Tagen/Jahren, App-Oberfläche (eigenes Paket).

### 14a. Schritt B (nach dem 12.12.2026, [Anwender])

Wortlaut: „erst im step B die Datensammlung und ausschläusung". Gehört dazu:
- **Ausblenden** der Geräte-Typgruppen (`fleet`, `pressure` inkl. `hose`, `building_part/system`)
  im Normalbaum der Infrastruktur und im „Nur Anlagen"-Baum der Vorgänge, Schalter „Alle Typen
  zeigen" unter *Ansicht › Baum* (je Benutzer, `users.ui_areas`), `HiddenInMainTree` an **einer**
  Stelle neben `infraTreeFor` (`construction_tree.go:87`), Schnittstellenfilter `?groups=` an
  `/api/v1/infrastructure/tree`, Picker-Parameter `Groups`; dabei fehlende Elternknoten beim
  Ausblenden lösen. Strg+K findet weiter alle Typen.
- **Eigenes Verzeichnis „Betriebsmittel"** und eigene Datensammlung, aufbauend auf `asset_links` und
  `infraTypeGroups`; eigener Entwurf, ob die Geräte aus `infrastructure` herausgezogen werden oder
  eine Sicht darüber liegt.

## 15. Festlegungen von Claude (zu bestätigen)

1. Wenige grobe neue Typen (`vehicle`, `trailer`, `pressure_device`, `hydraulic_unit`, `hose`,
   `building_part`, `building_system`) plus Ordnertyp `group` (für „Fuhrpark" u. Ä.); Feinheit
   über Feldsätze; Hallen bleiben `building`.
2. Typ → Bereich an einer Stelle (`infraTypeGroups`), später von Schritt B ersetzbar.
3. Geräte erben die Abteilung ihres Elternknotens wie jede Anlage; keine eigene Abteilungslogik.
4. Neue Geräte über das vorhandene Infrastruktur-Anlegeformular mit vorbelegtem Typ, nicht über den
   Assistenten „Neu anlegen".
5. Echte Typlisten: `infrastructure.go:19-26`, `bulk.go:30-36`, `infra_web.go:92-98`,
   `partners.go:412`, `icons.go:55`, `record_symbols.go:111`, `work_tree.go:120`; doppelte
   Beschriftungsliste zusammenführen, Enum-Test; Farben über Tokens.
6. Allgemeine Verknüpfungstabelle `asset_links` mit Art beider Enden und Rollen Standort / gehört
   zu / versorgt; Standort höchstens einmal je Gerät.
7. Kreise nur innerhalb von `part_of` verboten, über Rollen hinweg erlaubt.
8. Verknüpfung erbt keine Abteilung; sichtbar nur mit Sicht auf beide Enden, auch in der Historie;
   inaktive/vorgemerkte Ziele werden ausgefiltert.
9. Rückrichtung im vorhandenen Reiter „Verknüpfungen", kein neuer Reiter; Block „Standort und
   Zugehörigkeit" nur mit `CanEditInfra`; Reiter Meldetexte, Rüsttasten, Stillstandsgründe bei
   Fahrzeugen/Schläuchen/Gebäudetechnik ausgeblendet.
10. Drei neue Bereiche: Fuhrpark, Gebäude, Prüfpflichtiges (Leiste danach mit 12 voll;
    `sanitizeNavAssignment` hängt hinten an); Druckluft/Hydraulik/Schläuche unter Prüfpflichtiges,
    dort auch die übergreifende Fristenliste.
11. Seitenvorlagen: Bäume `tplBaum`, Listen `tplListe`, Erfassung `tplAktion`; Routen im Register.
12. Schläuche sind Anlagen (`hose`) und hängen im Baum unter ihrer Maschine; kein Sammelknoten,
    `part_of` nur zusätzlich, wenn der Schlauch woanders steht.
13. Schlauchwechsel als neue Prüfpflicht-Art `replacement` (Migration für den CHECK
    `infra_obligations_kind_check`) mit Nachfolger-Schlauch.
14. Auftrag aus Prüfpflicht: Erzeuger im Prüfpflicht-Lauf (`runObligationReminders`, 6 h), nicht im
    Wartungs-Scheduler; `obligation_id` am Auftrag ist die Herkunft; nur aus `inspection` und
    `replacement`; Typ `inspection` bzw. `preventive`; `CreateTask` mit Transaktion; höchstens ein
    offener Auftrag je Pflicht; Schalter je Pflicht (an für neue Geräte, aus für Bestand).
15. Abschluss schreibt Nachweis und nächste Frist über eine gemeinsame, vom Request gelöste Funktion;
    Nachweis verweist auf den Auftrag.
16. Fristenliste zeigt `inspection`, `risk_assessment`, `replacement`, je Zeile mit
    `obligationRightsFrom`.
17. Nur Option „zum Monatsende" jetzt; weitere Intervall-Einheiten später.
18. Energiemanagement = vorhandener Efficio-Export mit eigener Verbindung „Fuhrpark"; Raster 1 Tag
    vorgeschlagen (entschieden, Abschnitt 16 c).
19. Handeinträge über eingebaute Verbindung „Handeingabe", Protokoll `manual_entries` mit Storno;
    normale Einträge über `storeMappingValue`, Nachträge über zweite zugelassene Funktion
    `storeManualValueAt`.
20. Plausibilitätsgrenzen und Erfassungsstammdaten als Einstellung der Messstelle, nicht aus
    Feldsätzen.
21. Haltewert für Zählerstände aus Handeingabe; Nachträge bis 7 Tage mit Erfassungsrecht, älter nur
    `energy.admin`; Neurechnung des Tages.
22. Terminal über Schalter `fn_eintrag` (mit Migration, nur PDH, Karte); App-Oberfläche eigenes Paket.
23. Neue Rechte `fleet.*`, `fleet.entry`, `buildings.*`, `obligations.view/.admin`, zusätzlich zu
    `infrastructure.*`; gelten nur für Bereichsseiten und Handeingabe, die Rechte an der Anlage
    bleiben `infrastructure.*`; Migration gibt sie den Rollen mit dem passenden `infrastructure.*`-
    Recht samt Abteilung.
24. Alle neuen POST-Routen über `mirrorGate`, `gateRules`, `hasPermRec`.
25. Ausblenden im Normalbaum, Schalter „Alle Typen zeigen" und eigene Datensammlung sind Schritt B
    (Anwender); Betriebsstunden als Wartungsauslöser erst später.
26. Teilpakete 1 (und wenn möglich 2) vor dem 12.12., Rest danach.

## 16. Vom Anwender entschieden (08.12.2026, „Ok“ auf die Empfehlungen)

Die übrigen früheren Fragen sind durch Festlegungen in Abschnitt 15 entschieden (Typenliste, drei
Bereiche, Ausblenden → Schritt B, Freigabe der Handeinträge: Erfassen mit `fleet.entry`, Aufträge
nur für neue Pflichten, Schlauchkennzeichnung über Feldsatz und Etikett, Gebäude nur Technik).

a. **Umfang vor dem 12.12.:** nur Teil 1 (neue Typen + Verknüpfung in beide Richtungen). Teil 2–4
   danach, Schritt B nach diesen.
b. **Rechte:** `fleet.*`, `buildings.*`, `obligations.*` nur für die Bereichsseiten und die
   Handeingabe; an der einzelnen Anlage gelten weiter `infrastructure.*`.
c. **Energiemanagement:** der vorhandene Efficio-Export; Verbindung „Fuhrpark“ mit Raster 1 Tag,
   eine Zeile je Messstelle und Tag.
