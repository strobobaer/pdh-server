# Bauplan: Abgleich mit Nachschlagetabellen – Teil 1

Stand 27.11.2026 · Entwurf `docs/superpowers/specs/2026-11-26-abgleich-nachschlagen-design.md`
(vom Anwender am 26.11.2026 bestätigt, Entscheidungen A–D gelten) · Version 0.82.73 ·
Migration **228** · kein neues Recht (Abgleich: `sync.view` / `sync.edit` / `sync.run`).

Teil 1 ist der erste der drei Teile aus Abschnitt 5 des Entwurfs:

1. **Nachschlagen** (Entwurf 3.1): Zahlenspalten der Quelle über Nachschlagetabellen in
   Texte auflösen.
2. **Ziel je Zeile** (Entwurf 3.2): eine Ja/Nein-Spalte entscheidet, ob aus der Zeile
   eine Störung oder ein Ticket wird.
3. **Meldender** (Entwurf 3.6): Textspalte als „Gemeldet von“, erkannter Benutzer oder
   externer Name.

Teil 2 (Anlage, Anlagenteil, Kategorie, Stillstandsgrund mit Zuordnungslisten) und
Teil 3 (Kommentare herein, Vorlage) folgen als eigene Pakete.

## 1. Was der Anwender danach kann

- In Schritt 1 „Quelle“ je Zahlenspalte eine Nachschlagetabelle angeben (Tabelle,
  Spalte mit der Nummer, Spalte mit dem Text). Der Text steht danach überall dort zur
  Verfügung, wo heute eine Fremdspalte steht – auch als festes Feld, als Vorgabe und
  im Trockenlauf.
- In Schritt 2 „Ziel“ festlegen: „Immer Ticket“, „Immer Störung“ oder „Je nach Spalte“.
  Bei „Je nach Spalte“ zusätzlich die Ja/Nein-Spalte und der Wert, der eine Störung
  bedeutet (alles andere wird ein Ticket, leer ebenfalls Ticket).
- Je Zielart eigene Vorgaben (Störung: Schweregrad, Ticket: Priorität) und eigene
  Zuordnungen, soweit die Felder abweichen.
- Eine Fremdspalte dem Feld „Gemeldet von“ zuordnen. Passt der Text auf genau einen
  PDH-Benutzer, wird dieser als Meldender eingetragen (und benachrichtigt); sonst
  steht der Text als externer Meldender am Vorgang.
- Der Trockenlauf zeigt je Zeile Ziel, aufgelöste Texte und den Meldenden.

## 2. Migration 228 (`228_sync_lookups.up.sql`)

```sql
CREATE TABLE IF NOT EXISTS sync_lookups (
    id             UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    profile_id     UUID NOT NULL REFERENCES sync_profiles(id) ON DELETE CASCADE,
    position       INT  NOT NULL DEFAULT 0,
    label          TEXT NOT NULL DEFAULT '',
    foreign_column TEXT NOT NULL,
    lookup_schema  TEXT NOT NULL,
    lookup_table   TEXT NOT NULL,
    key_column     TEXT NOT NULL,
    text_column    TEXT NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (profile_id, foreign_column)
);
CREATE INDEX IF NOT EXISTS idx_sync_lookups_profile ON sync_lookups(profile_id);

ALTER TABLE sync_profiles
    ADD COLUMN IF NOT EXISTS row_target_column      TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS row_target_fault_value TEXT NOT NULL DEFAULT '';

ALTER TABLE tickets ADD COLUMN IF NOT EXISTS reporter_name VARCHAR(255);
ALTER TABLE faults  ADD COLUMN IF NOT EXISTS reporter_name VARCHAR(255);
```

Keine Änderung an bestehenden Profilen: leere Werte heißen „wie bisher“ (ein Ziel,
keine Nachschlagetabelle, kein Meldender). Kein neues Recht.

## 3. Modell und Speicher (`internal/modules/extsync`)

- `model.go`: `Lookup` (ID, ProfileID, Position, Label, ForeignColumn, Schema, Table,
  KeyColumn, TextColumn); `Profile.RowTargetColumn`, `Profile.RowTargetFaultValue`;
  Feldkatalog erhält `reporter_name` („Gemeldet von“, Text, 255) für Ticket und Störung.
- **Virtuelle Spalte:** `Lookup.FieldKey()` = `nachschlag:<foreign_column>`. Sie steht
  in `FieldMap.ForeignColumn` und wird von `inboundColumns` **nicht** als echte Spalte
  gelesen. Anzeigename: `<label>.<text_column>` (leeres Label → Tabellenname).
- `lookups.go` (neu): `Lookups(ctx, profileID)`, `ReplaceLookups(ctx, profileID,
  []Lookup)` (in einer Transaktion, wie `ReplaceMaps`), `LookupValues(ctx, f Foreign,
  d Dialect, lookups, keys []string) (map[string]string, error)` – **eine** Abfrage je
  Nachschlagetabelle und Seite (`WHERE [key] IN (…)`, höchstens 1000 Werte je Abfrage,
  sonst in Stapeln), Ergebnis `Nummer → Text`.
- `store.go`: `SaveProfile` speichert die beiden neuen Spalten mit; sie zählen zu
  „changed“ (Profil wird wieder Entwurf). Neue Spalten in `profileCols`/`scanProfile`.
  `DeleteProfile` räumt Nachschlagetabellen per Fremdschlüssel mit ab.
- `limits.go` bzw. `model.go`: `MaxLookups = 8` je Profil (Entwurf 3.1).

## 4. Lauf (`internal/modules/extsync/inbound.go`)

### 4.1 Nachschlagen auflösen

Nach dem Lesen einer Seite, **vor** `readRow`:

1. Für jede Nachschlagetabelle die Rohwerte der Seite sammeln (leer zählt nicht).
2. `LookupValues` je Tabelle einmal aufrufen (nicht je Zeile).
3. In jeder Zeile die virtuelle Spalte `nachschlag:<foreign_column>` auf den Text
   setzen; unbekannte Nummer → Spalte bleibt leer, die Zeile kommt trotzdem, ein
   Hinweis landet im Lauf (`Run.Errors` mit Feld `lookup`, höchstens einmal je
   Nummer und Lauf, um die Liste nicht zu fluten).
4. Die Änderungsmarke (`RowMark`) nimmt die aufgelösten Texte mit – ändert sich der
   Text in der Nachschlagetabelle, gilt die Zeile als geändert, ohne dass die Quelle
   angefasst wurde. Das ist gewollt (Titel soll dem neuen Text folgen).
5. Fehler beim Lesen einer Nachschlagetabelle beenden den Lauf mit klarer Meldung
   („Nachschlagetabelle Anlagen nicht lesbar: …“); nichts wird halb geschrieben.

Im Probelauf gilt dasselbe (Vorschau zeigt die Texte).

### 4.2 Ziel je Zeile

- `Profile.RowTargetColumn` gesetzt → je Zeile `targetType` bestimmen:
  Wert getrimmt, ohne Groß/Klein, in `{true,1,ja,y,yes,j}` → Störung, sonst Ticket
  (auch leer). `RowTargetFaultValue` legt fest, welcher Wert Störung ist
  (Vorgabe `true`); `{false,0,nein,n,no}` und leer sind immer Ticket.
- Das Ziel wird am Datensatz festgehalten: `sync_links.ref_type` bekommt den Typ der
  Zeile (schon vorhanden). Wechselt der Wert später, wird **nichts** umgewandelt
  (Entscheidung A): das PDH schreibt einen Verlaufseintrag „im Fremdsystem jetzt
  Störung“ – dafür genügt ein `HistoryNote` beim Abgleich, wenn der neue Typ vom
  `ref_type` der Verknüpfung abweicht.
- Feldsätze: `Fields(targetType)` je Zeile. Zuordnungen, deren PDH-Feld es im Ziel
  der Zeile nicht gibt (z. B. `priority` bei einer Störung), werden für diese Zeile
  übergangen statt als Fehler gemeldet. Die Pflichtfeldprüfung und die Vorgaben
  richten sich nach dem Ziel der Zeile.
- Ohne `RowTargetColumn` läuft alles wie heute (ein Ziel, `Profile.TargetType`).

### 4.3 Meldender

- Feld `reporter_name`, Richtung herein/beides, ohne festen Wert.
- Beim Anlegen (und beim ersten Abgleich) sucht das PDH den Benutzer:
  `internal/modules/extsync/reporter.go` mit `FindReporter(ctx, db, text)
  (userID string, ok bool, err error)` – Vergleich ohne Groß/Klein gegen
  `users.username`, `lower(first_name || ' ' || last_name)` und `personnel_number`,
  nur aktive Benutzer; mehrere Treffer gelten als „nicht erkannt“ (kein Raten).
- Erkannt: `values["reporter_user"]` (kein Tabellenfeld) geht an das Ziel, das damit
  `created_by` setzt und die Benachrichtigung an diesen Benutzer auslöst.
- Nicht erkannt: `reporter_name` wird geschrieben (neue Spalte).
- Im Verlauf steht in beiden Fällen „Gemeldet von …“.
- Anzeige: Ticket- und Störungsseite zeigen den externen Meldenden neben dem Ersteller
  (`web/templates/widgets/…`, `internal/web`), nur wenn gesetzt.

## 5. Oberfläche (`internal/web`, `web/templates/widgets`)

### 5.1 Schritt 1 „Quelle“ – Karte „Nachschlagen“

- Tabelle der Nachschlagetabellen: Bezeichnung, Spalte der Quelle (Auswahl aus den
  Spalten der Quelle), Tabelle (Auswahl aller Tabellen), Nummernspalte, Textspalte
  (Spalten der gewählten Tabelle, per htmx nachgeladen wie beim Anlagedatum).
- Höchstens 8 Zeilen, drei leere Zeilen zum Anlegen (`sync_pair_slots`-Muster).
- Speichern im selben Formular wie die Quelle (`POST /sync/{id}/source-web`), Felder
  `lk_label`, `lk_column`, `lk_table`, `lk_key`, `lk_text` je Zeile.
- Trockenlauf und Zuordnungen bieten die virtuellen Spalten mit Anzeigenamen an
  (`nachschlag:<spalte>` → „Anlage.Name“).

### 5.2 Schritt 2 „Ziel“ – Ziel je Zeile und Meldender

- Auswahl „Aus einer Meldung wird“: `ticket`, `fault`, `spalte` (neu).
  Bei `spalte`: Spalte (Ja/Nein-Spalte der Quelle) und Wert für „Störung“.
- Vorgabewerte: Reiter/Blöcke „Ticket“ und „Störung“ (nur sichtbar, wenn das Profil
  beide Arten erzeugen kann); gespeichert als `defaults` je Feld – die Felder sind
  ohnehin je Zielart verschieden.
- `reporter_name` erscheint im Schritt „Zuordnungen“ wie jedes andere Feld (kommt aus
  `Fields`), ohne Sonderfall im Formular.

### 5.3 Handbuch

- Kapitel „Abgleich mit Fremdsystemen“ (`web/templates/help.gohtml`): neuer Abschnitt
  „Mehrere Tabellen nutzen“ mit Nachschlagen, Ziel je Zeile und Meldender, „So geht's“-
  Schritte. `TestHelpCoversAllPages` bleibt grün (keine neue Seite, nur ein Abschnitt).

## 6. Tests

- `lookup_test.go`: Auflösen mit Attrappe (eine Abfrage je Seite, Stapel über 1000,
  unbekannte Nummer, leere Werte, Fehler der Nachschlagetabelle).
- `target_per_row_test.go`: Ja/Nein-Auswertung (true/1/ja/leer, Groß/Klein), Feldsätze
  je Zeile, Wechsel des Werts schreibt nur einen Vermerk.
- `reporter_test.go`: Erkennung (Benutzername, Vor- und Nachname, Personalnummer,
  doppeldeutig, inaktiv), externer Name.
- `store_integration_test.go`: Nachschlagetabellen speichern/lesen/löschen, geänderte
  Spalten setzen das Profil auf Entwurf.
- `inbound_integration_test.go`: eine Seite mit Nachschlagen und Ziel je Zeile legt
  Ticket **und** Störung an, zweiter Lauf ändert nichts.
- Labor (`deploy/lab/mssql/seed.sql`): Tabellen `Fault`, `Anlage`, `Art` als
  Nachbildungen des Anwenderbeispiels.

## 7. Reihenfolge der Arbeit

1. Migration 228, `migrations/checksums.txt` nachziehen.
2. Modell + Speicher (Nachschlagetabellen, neue Profilspalten, `reporter_name`).
3. Lauf: Nachschlagen auflösen (4.1) mit Tests.
4. Lauf: Ziel je Zeile (4.2) mit Tests.
5. Lauf: Meldender (4.3) mit Tests.
6. Oberfläche Quelle und Ziel.
7. Anzeige des externen Meldenden an Ticket und Störung.
8. Handbuch, `CHANGELOG.md`, `VERSION` 0.82.73.
9. `go vet ./...`, `go test ./...`, Labor-Integrationstests, Browserprüfung.

## 8. Grenzen (bewusst nicht in Teil 1)

- Anlage, Anlagenteil, Kategorie, Stillstandsgrund und deren Zuordnungslisten (Teil 2).
- Kommentare herein und die Vorlage „Störmeldung mit Anlage …“ (Teil 3).
- JOIN oder Sicht als Quelle: der Abgleich liest weiter genau eine Tabelle.
- Schreiben in Nachschlagetabellen: nur lesend.
