# KI-Zugang (MCP): Import/Export und Abgleich mit Fremdsystemen (0.82.94) – Entwurf

Stand 30.11.2026. Wünsche des Anwenders: „Mcp soll zusätzlich beim Import Export helfen“ und
„Es soll Zuordnungen direkt anlegen dürfen, die Datenbank lesen und selbst ein Template
erstellen, welches zur bidirektionalen Anbindung an ein externes System mit Vorschlägen und
Bestätigung, Tests und Scharfschaltung funktioniert.“

Grundlage: Bestandsaufnahmen vom 30.11.2026 (Werkzeuge der Verbindungsseite, Abgleich
`internal/modules/extsync`). Der Abgleich kann heute schon beide Richtungen je Feld
(herein / hinaus / beides), mit Ablauf Entwurf → Trockenlauf → Schreibversuch → scharf.

## Entscheidungen des Anwenders (30.11.2026)

1. **Scharfschalten macht ein Mensch im PDH.** Das KI-Werkzeug baut und testet das Profil und
   stellt eine Freigabe-Anfrage; scharf schaltet eine Person mit `sync.run` auf der
   bestehenden Bestätigungsseite (Zahlen des Trockenlaufs). Kein MCP-Werkzeug ruft
   `Store.Arm` auf (Wächtertest).
2. **Datenbank lesen:** gebaute Abfragen immer (Tabellen, Spalten, Schlüssel, Beispielzeilen
   ≤ 20, Werte einer Spalte); frei geschriebene Leseabfragen nur, wenn der Login der
   Verbindung nachweislich nur lesen darf (SQL Server: nur `db_datareader`, keine Schreib-,
   ALTER- oder CONTROL-Rechte; MySQL: `READ ONLY`-Transaktion; SQLite: `mode=ro`).
3. **Tests:** Trockenlauf und Schreibversuch darf das KI-Werkzeug selbst starten – außer die
   Fremdtabelle hat eigene Trigger; dann nur ein Link, bestätigt wird im PDH.
4. **Neue Zeilen im Fremdsystem anlegen** (im PDH angelegter Vorgang erscheint dort) kommt
   später als eigenes Paket; dieses Paket nutzt den heutigen Umfang (herein, Änderungen
   hinaus, Kommentare).

## Rechte

- `mcp.write` „KI-Zugang (MCP): Zuordnungen und Abgleich-Entwürfe anlegen und testen“ – ohne
  dieses Recht sind alle schreibenden Werkzeuge unsichtbar.
- `mcp.read_external` „KI-Zugang (MCP): Fremddatenbanken lesen (Daten gehen an den
  KI-Anbieter)“.
- Beide per Migration für Rollen mit `system.manage_roles` (wie `mcp.use`).
- Zusätzlich gelten immer die Fachrechte: `import.read/write`, `export.read/write`,
  `sync.view/edit/run`, je Abteilung (`hasPermRec` am Profil, `assetGuardFor` je Anlage).
- Zugangsschlüssel bekommen eine Art: **nur lesen** (Standard) oder **lesen und schreiben**;
  schreibende Werkzeuge erscheinen nur mit Schreib-Schlüssel und `mcp.write`.

## Werkzeuge

Lesend (Import/Export):
`io_connections`, `io_connection_info` (Zugangsdaten immer geschwärzt), `io_mappings`,
`io_source_values` (gespeicherte Werte; live nur mit `import.execute/write` und enger Grenze),
`io_export_sources`, `io_asset_tree` (nach Abteilung gefiltert), `io_suggest_mappings`
(Vorschläge ohne Sprachmodell), `calc_values`, `calc_inputs`.

Lesend (Fremddatenbank, `mcp.read_external`):
`db_tables`, `db_describe` (Spalten, Typen, Schlüssel, Trigger, rowversion), `db_preview`
(gebaut, Filter über `ValidateFilter`, ≤ 20 Zeilen), `db_distinct` (≤ 50 Werte), `db_query`
(nur mit Nur-lesen-Login, eine Anweisung, erweiterte Sperrliste, ≤ 200 Zeilen, 10 s).
Spalten mit Namen wie Kennwort/Token werden ausgeblendet, Zellen auf 500 Zeichen gekürzt.

Lesend (Abgleich): `sync_profiles`, `sync_profile` (Zustand, Teststufen, Zuordnungen, Läufe,
Warteliste).

Schreibend (`mcp.write`, nie an einem scharfen Profil):
- `io_mappings_create` – Zuordnungen direkt anlegen (Sammel-Anlage mit allen Prüfungen),
  Herkunft „über KI-Zugang“ in der Notiz.
- `sync_template_save` / `sync_template_list` / `sync_template_get` – übertragbare Vorlagen
  (Tabelle `sync_templates`, ohne IDs; Anlagen als Pfad, beim Anwenden zugeordnet).
- `sync_profile_draft` – Profil im Zustand Entwurf aus Vorlage oder Angaben anlegen bzw.
  ändern (gleiche Prüfungen wie die Formulare).
- `sync_propose_maps` – Vorschlag für Feld- und Zuordnungslisten.
- `sync_test_dry`, `sync_test_write` (Regel 3).
- `sync_request_arm` – Freigabe-Anfrage mit den Zahlen der Bestätigungsseite und Link;
  Benachrichtigung an Personen mit `sync.run` in der Abteilung.

Zusatzangaben an Anlagen und Anlagenteilen (Anwender 30.11.2026: „ok das ist ja das was
ich meinte“) – **keine neuen Tabellen oder Spalten durch die KI**, weder im PDH noch im
Fremdsystem (Schema gehört den Migrationen bzw. dem Betreiber des Fremdsystems):
- `fieldset_propose` – Feldsatz für ein Modul (vor allem Infrastruktur) vorschlagen: Name,
  Felder, Typen, Einheiten, Auswahlwerte, automatische Zuordnung (z. B. nach Typ). Landet als
  Vorschlag mit Link; **angelegt wird erst nach Bestätigung im PDH** (Recht
  `fieldsets.manage`). **Titel nach dem Fremdsystem** (Anwender 30.11.2026: „den Feldsatz
  sollte man dann dem Fremdsystem nach betiteln können“): Der Vorschlag trägt als Name den
  Namen des Fremdsystems bzw. der Verbindung oder des Abgleich-Profils (z. B. „SAP PM“,
  „Leitsystem Halle 2“); der Name ist vor dem Bestätigen änderbar. Der Feldsatz merkt sich,
  zu welcher Verbindung bzw. welchem Profil er gehört, damit die KI und die Oberfläche die
  Felder je Fremdsystem zeigen (z. B. „Felder aus SAP PM“ an der Anlage).
- `fieldset_values_set` – Feldwerte an Anlagen und Anlagenteilen setzen (Feldsatz muss
  bestehen und der Anlage zugeordnet sein; Recht `infrastructure.edit` an der Anlage).
- `fieldsets_list` – vorhandene Feldsätze und Felder lesen.
- Für das Fremdsystem kann die KI ein SQL-Skript **als Text** vorschlagen, ausgeführt wird
  es nie über das PDH.

## Sicherheit

Spiegel und Wartungssperre wie alle Schreibwege; einmalige Ausführung per `request_id`;
Protokoll aller schreibenden Aufrufe (`mcp_calls`, sichtbar mit `mcp.admin`); eigener Takt
für Schreib- und Fremd-DB-Werkzeuge; Websuche nie über MCP. Mit behoben: die Sperrliste der
frei geschriebenen Abfragen auf Verbindungsseiten (SQL Server ohne Nur-lesen-Transaktion).

## Version

0.82.94, Migration nach 0.82.93. Handbuch (KI-Zugang, Abgleich, Administration),
Änderungsprotokoll.
