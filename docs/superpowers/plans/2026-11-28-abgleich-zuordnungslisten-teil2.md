# Bauplan: Abgleich mit Zuordnungslisten – Teil 2

Stand 28.11.2026 · Entwurf `docs/superpowers/specs/2026-11-26-abgleich-nachschlagen-design.md`
(Abschnitte 3.3–3.5) · Version 0.82.73 · Migration **229** · kein neues Recht
(Abgleich: `sync.view` / `sync.edit` / `sync.run`).

Teil 2 der drei Teile aus Abschnitt 5 des Entwurfs. Teil 1 (Nachschlagen, Ziel je
Zeile, Meldender) steht in `2026-11-27-abgleich-nachschlagen-teil1.md`; Teil 3
(Kommentare herein, Vorlage) folgt als eigenes Paket.

## 1. Was der Anwender danach kann

- Im Schritt **Zuordnungen** vier Listen pflegen: **Anlage**, **Anlagenteil**,
  **Kategorie** und **Stillstandsgrund**. Links die Nummer des Fremdsystems,
  rechts der PDH-Eintrag; je Liste drei freie Zeilen zum Nachtragen und ein
  „entfernen“ an jeder gespeicherten Zeile.
- Eine Nummer ohne Zuordnung ist **kein Fehler**: die Meldung kommt ohne Anlage,
  Kategorie bzw. Grund herein. Solche Nummern erscheinen in der Liste als
  „nicht zugeordnet“ (Zähler neben der Überschrift) und der Lauf nennt sie einmal
  als Hinweis.
- Ist ein **Anlagenteil** zugeordnet, hängt die Meldung an der Unteranlage, sonst
  an der Anlage. Der **Stillstandsgrund** gibt es nur an der Störung; beim Ticket
  bleibt der gelieferte Text in der Beschreibung.
- Die Listen gelten je Profil und werden **einmal je Lauf** gelesen, nicht je
  Zeile.

## 2. Migration 229 (`229_sync_map_entries.up.sql`)

```sql
CREATE TABLE IF NOT EXISTS sync_map_entries (
    id          uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    profile_id  uuid NOT NULL REFERENCES sync_profiles(id) ON DELETE CASCADE,
    kind        text NOT NULL CHECK (kind IN ('asset','asset_part','category','downtime_reason')),
    foreign_key text NOT NULL,
    target_id   uuid,           -- NULL = gesehen, (noch) nicht zugeordnet
    seen_at     timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (profile_id, kind, foreign_key)
);
CREATE INDEX IF NOT EXISTS sync_map_entries_profile_idx ON sync_map_entries (profile_id, kind);
```

Nur hinzufügend. Kein neues Recht. `target_id` ohne Fremdschlüssel: die Kennung
zeigt je Art auf eine andere Tabelle (`infrastructure`, `categories`,
`downtime_reasons`), ein einzelner Fremdschlüssel ginge nicht.

## 3. Modell und Speicher (`internal/modules/extsync/mapentries.go`)

- Arten `KindAsset`, `KindAssetPart`, `KindCategory`, `KindDowntimeReason`; Liste
  `MapKinds` in der Reihenfolge der Oberfläche; `MapKindLabel` liefert den
  deutschen Namen („Anlage“, „Anlagenteil“, „Kategorie“, „Stillstandsgrund“).
- `MapEntry` (ID, ProfileID, Kind, ForeignKey, TargetID, SeenAt) mit `Mapped()`.
- `Store.MapTargets` – je Art `Nummer → Kennung`, **eine** Abfrage je Lauf.
- `Store.ListMapEntries` – gespeicherte und nur gesehene Nummern.
- `Store.SetMapEntry` – zuordnen oder Zuordnung aufheben (Eintrag bleibt stehen).
- `Store.DeleteMapEntry` – Nummer ganz entfernen.
- `Store.NoteMapSeen` – gesehene, nicht zugeordnete Nummern merken; ein Fehler
  hält den Lauf nicht an.

## 4. Lauf (`internal/modules/extsync/inbound.go`)

- `resolveRefs` übersetzt die Felder mit `PDHField.Kind == "ref"` über
  `mapTargets[RefKind][nummer]` in eine PDH-Kennung. Nicht zugeordnete Nummern
  werden aus der Zeile **gelöscht**, einmal je Nummer als Hinweis gemerkt
  (`lookupMissing`) und – außer im Trockenlauf – über `NoteMapSeen` gespeichert.
- Ist `asset_part_id` gesetzt, wird es nach `infrastructure_id` kopiert; das Feld
  `asset_part_id` selbst entfällt immer (Anlagenteil hat Vorrang).
- `mapTargets` wird einmal je Lauf geladen (Entwurf 3.9).

## 5. Oberfläche (`internal/web`, `web/templates/widgets/sync_maps.gohtml`)

- `sync_mapentries.go`: Ansichtsmodell (`syncMapKindView` je Art mit Zeilen,
  Auswahl und Zähler) und das Lesen des Formulars (`syncMapChangesFromForm`),
  beides getrennt von der Datenbank, damit es ohne sie prüfbar bleibt.
- Die Karte **„Zuordnungslisten“** steht im Schritt Zuordnungen im selben
  Formular (`POST /sync/{id}/maps-web`); gespeichert wird mit den übrigen
  Zuordnungen. Felder: `m_n_<art>` (Zeilenzahl), `m_key_<art>_<i>`,
  `m_tgt_<art>_<i>`, `m_del_<art>_<i>`.
- **Rechte (Entwurf 3.3):** als Anlage und Anlagenteil stehen nur Anlagen zur
  Wahl, die die Person bearbeiten darf (`infrastructure.edit`, je Abteilung; ohne
  Abteilung das Recht überall). Die Entscheidung wird je Abteilungssatz einmal
  getroffen, nicht je Anlage.
- Ein Zielwert, der keine Kennung ist, wird beim Lesen des Formulars übergangen –
  die Auswahl kommt aus der Liste.

## 6. Handbuch und Änderungsprotokoll

- `web/templates/help.gohtml`: Abschnitt „Mehrere Tabellen nutzen“ im Kapitel
  „Abgleich mit Fremdsystemen“ (Nachschlagen, Ziel je Zeile, Meldender,
  Zuordnungslisten, „So geht's“).
- `CHANGELOG.md` 0.82.73: Punkt „Abgleich: Zuordnungslisten“, Migration 229 in
  der Zeile zur Datenbank.

## 7. Tests

- `internal/modules/extsync/mapentries_test.go`: zugeordnete und nicht
  zugeordnete Nummer, Hinweis genau einmal (Merker), Anlagenteil vor Anlage,
  leere Werte, fehlende Listen, deutsche Namen. Ergebnis: grün.
- `internal/web/sync_mapentries_test.go`: Lesen des Formulars (leere Zeilen,
  Löschen, ungültige Kennung, alle vier Arten), Ansicht ohne Datenbank, Rendern
  der Karte samt „entfernen“ nur an gespeicherten Zeilen. Ergebnis: grün.
- `pkg/database` (`TestMigrationsFrozen`): Prüfsumme für 229 eingetragen.

## 8. Vorschlag nach dem Namen (Entwurf 3.3/3.4)

Der Fremdwert einer Zeile ist der Schlüssel der Zuordnung. Liefert die Quelle
einen Namen – als eigene Textspalte oder über eine Nachschlagetabelle (dann steht
der aufgelöste Text in der Zeile) –, ist dieser Name der Schlüssel und damit
vergleichbar:

- `syncMapNorm` vergleicht ohne Groß/Klein und mit einfachen Leerzeichen,
- `syncMapLeaf` schneidet den letzten Pfadabschnitt ab („Halle 1 › Presse“ →
  „Presse“),
- genau ein Treffer über den ganzen Namen oder den Pfadabschnitt → Vorschlag,
  mehrere Treffer → **kein** Vorschlag (kein Raten),
- sonst genau ein ähnlicher Treffer (Anfang oder Teil des Pfadabschnitts) →
  Vorschlag, als „ähnlich“ gekennzeichnet.

Der Vorschlag steht in der Auswahl vorausgewählt und als Vorschlag beschriftet;
gespeichert wird er erst mit „Zuordnungen speichern“. Bei einer reinen Nummer
bleibt der Vorschlag leer – eine Nummer lässt sich nicht erraten.

## 9. Kategorie beim Zuordnen anlegen (Entwurf 3.4)

Feld `m_new_<art>_<i>` neben jeder Zeile der Kategorie-Liste (nur dort, und nur
mit dem Recht `categories.manage`). Beim Speichern legt `syncMapNewCategory` die
Kategorie an und ordnet sie zu. Gibt es den Namen schon (ohne Groß/Klein), wird
die vorhandene verwendet statt einen Fehler zu melden. Name 1 bis 60 Zeichen,
Vorgabefarbe `#6366f1`, Symbol `ti-hash`.

## 10. Grenzen (bewusst nicht in Teil 2)

- Anlagenteil-Liste zeigt dieselben Anlagen wie die Anlagen-Liste (keine
  Einschränkung auf Unteranlagen).
- Der Vorschlag greift nur, wenn die Quelle einen Namen liefert; bei einer reinen
  Nummer bleibt er leer.
- Kommentare herein und die Vorlage „Störmeldung mit Anlage …“ (Teil 3).
