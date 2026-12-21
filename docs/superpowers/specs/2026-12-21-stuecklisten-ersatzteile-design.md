# Entwurf: Stücklisten unter „Ersatzteile“ (Vorgangsstamm und Anlage)

Stand 21.12.2026 · Entwurf zur Bestätigung, noch kein Code · Bezug: Wunsch des Anwenders
vom 21.12.2026 („Unter Ersatzteile soll es auch die Möglichkeit geben Stücklisten anzulegen“),
Wunsch 14.12.2026 „Anlagen-Stückliste“ (Reiter Ersatzteile am Anlagenstamm).

## 1. Ziel

Eine **Stückliste** ist eine benannte, wiederverwendbare Liste von Ersatzteilen mit Menge.
Sie ersetzt das wiederholte Zusammensuchen derselben Teile (z. B. „Wartungssatz Pumpe P-12“,
„Riemenwechsel Förderband“).

- Sie entsteht aus der Teileliste eines Vorgangs („Als Stückliste speichern“) oder neu im
  Stücklisten-Editor.
- Sie wird in einen Vorgang **übernommen** und dort wie gewohnt reserviert.
- Sie kann an eine **Anlage** (und optional an eine Anlagenart) gehängt werden. So wird sie
  zur Anlagen-Stückliste aus dem Wunsch vom 14.12.
- Einträge dürfen **nicht angelegte Teile** sein (Freitext mit Nummer/Bezeichnung). Sie sind
  markiert („nicht im Lager“) und lassen sich später mit einem echten Teil verknüpfen.
- **Die Stückliste bucht nichts.** Nur das Reservieren im Vorgang bucht.

## 2. Bedienung

Ort: Reiter **Ersatzteile** im Vorgangsstamm (Störung, Ticket, Aufgabe, Wartungsauftrag; der
Reiter wird gerade in `D:\pdh-meldungen` gebaut) und Reiter **Ersatzteile** am Anlagenstamm.

Im Vorgang, oberhalb der Teileliste:

1. **Stückliste übernehmen**: Auswahl aus Stücklisten, zuerst die der Anlage des Vorgangs, dann
   alle sichtbaren. Vorschau mit Haken je Position und Menge (Faktor „× n“ möglich).
   „Übernehmen“ legt je Position eine Vormerkung an (wie „Teil hinzufügen“). Mit dem Knopf
   „Gleich reservieren“ wird zusätzlich je Position reserviert, soweit der Lagerort gewählt
   und Bestand da ist. Ohne Lagerort bleibt es eine Vormerkung.
2. **Als Stückliste speichern**: aus der aktuellen Teileliste des Vorgangs; Name, optional Anlage.
   Freitext-Positionen werden mitgenommen.
3. Pro Zeile: Hinweis „aus Stückliste X“ (Herkunft, nur Anzeige).

Positionen ohne angelegtes Teil lassen sich nicht reservieren. Sie erscheinen im Vorgang als
Freitext-Zeile „Bedarf, nicht im Lager“ mit Knopf „Teil anlegen/zuordnen“ (nur mit Recht
`inventory.create`).

Am Anlagenstamm: Reiter zeigt die Stücklisten der Anlage (und der Anlagenart), die bisher
verwendeten Teile (gelb als Vorschlag, wie am 14.12. festgelegt; bestätigen durch die
verantwortliche Person oder Admin mit „Originalteil“/„Alternativartikel“) und Unteranlagen nur
bis zur Ebene „Linie“.

Eigene Seite: `Lager → Stücklisten` (Liste links, Editor in der Mitte, Menüband wie bei den
übrigen Baum-/Detailseiten). Import Excel/CSV (Spalten: Nummer, Bezeichnung, Menge, Einheit,
Bemerkung) – wie am 14.12. entschieden; Zuordnung zu vorhandenen Teilen über Teilenummer,
Rest wird Freitext und markiert. Einlesen mit Vorschau, nichts wird ohne Bestätigung angelegt.

## 3. Datenmodell (Vorschlag)

Migration **431** (Nummer vor dem Merge gegen `origin/main` und `D:\pdh-meldungen` prüfen),
Datei `431_part_boms.up.sql`:

`part_boms`
- `id uuid pk` (UUIDv7 per Anwendung, kein `gen_random_uuid()`)
- `name text not null`, `description text`, `active bool default true`
- `department_id uuid null` (Abteilung, steuert Sicht und Recht wie bei Teilen)
- `infrastructure_id uuid null` (Anlage; Verweis auf `infrastructure`, ON DELETE SET NULL)
- `infra_kind text null` (Anlagenart, falls im Bestand ein Feld dafür existiert – Frage 4)
- `created_by`, `created_at`, `updated_at`
- Eindeutig: `(lower(name), coalesce(department_id, nil))`

`part_bom_items`
- `id uuid pk`, `bom_id uuid fk ON DELETE CASCADE`, `pos int`
- `part_id uuid null` (Verweis `spare_parts`, ON DELETE SET NULL → Position wird Freitext)
- `free_number text`, `free_name text` (Pflicht, wenn `part_id` leer; CHECK)
- `qty numeric(12,3) > 0`, `unit text`, `note text`
- `suggested bool default false`, `confirmed_by`, `confirmed_kind text` ('original' | 'alternative'),
  `confirmed_at` (für den gelben Vorschlag an der Anlage)

Herkunft im Vorgang: die vier Vormerkungstabellen (`fault_/ticket_/task_/maintenance_task_pending_parts`)
bekommen `bom_id uuid null` (nur Anzeige „aus Stückliste“, kein Zwang). Freitext-Bedarf im
Vorgang braucht keine neue Tabelle, solange die Vormerkung `part_id` voraussetzt: Vorschlag ist
eine kleine Tabelle `record_part_needs` (`ref_type`, `ref_id`, `free_number`, `free_name`, `qty`,
`bom_id`), gelöscht mit dem Vorgang. (Alternative: `part_id` in den Vormerkungen nullbar machen –
würde den Trigger `pdh_reservation_return` und die Sicht `spare_part_reservations` berühren, deshalb
nicht empfohlen.)

Migrationsregeln: nie ändern, vor dem Merge zweimal gegen frische Postgres laufen lassen,
`TestMigrationsFrozen` fortschreiben.

## 4. Rechte

Neu per Migration (Kategorie Lager/Ersatzteile aus `permCategoryOrder`), Rollen mit bisherigem
`inventory.edit` erhalten sie mit, damit niemand ausgesperrt wird:

| Recht | Zweck | Einordnung `hierarchy.go` |
|---|---|---|
| `inventory.bom` | Stücklisten anlegen, ändern, importieren, an Anlage hängen | `"inventory.bom": {"inventory.view"}` |
| `inventory.bom_apply` entfällt | Übernehmen in einen Vorgang folgt der bestehenden Material-Regel (`materialGate`: Bearbeiten-Recht der Art oder beteiligt, offene Vorgänge) | – |

- Lesen/Ansehen: `inventory.view` (Sicht über Abteilung, `sightCond`).
- Alle Datensatzwege mit `h.hasPermRec(r, "inventory.bom", "part_bom", id)`; `part_bom` in
  `recordPermFor` und, wegen Administrator-Stammabteilung, in `adminHomeRecordRe`/`adminHomeRefType`
  (`admin_home_gate.go`) eintragen.
- Anhängen an eine Anlage zusätzlich `infrastructure.edit` am Datensatz der Anlage
  (`hasPermRec(..., "infrastructure", id)`); Bestätigen von Vorschlägen: verantwortliche Person
  der Anlage oder Admin (`infrastructure.responsible_to`, wie 14.12.).
- Endgültiges Löschen nur Bereichsadministrator `inventory.admin` (`h.isAreaAdmin`, Eintrag in
  `gateRules`); normales Löschen = „inaktiv setzen“.
- `/api/v1`: schreibende Wege brauchen Regel in `gateRules`; lesende Wege ebenso
  (`TestAPIV1WritesAreGuarded`/`ReadsAreGuarded`). Handbuch „Administration“ und `### Sicherheit`
  im Änderungsprotokoll ergänzen.
- Die Seite `/inventory/boms` braucht Eintrag in `pageTemplateDefs` und im Register
  (`TestEveryPageExactlyOneTemplate`, `TestDetailPrintRoutesRegistered`).

## 5. Buchungsregeln

- Stücklisten und deren Positionen sind **Planung, keine Buchung**. Kein Eintrag in
  `stock_movements`, keine Veränderung von Bestand oder Reservierungen.
- „Übernehmen“ ruft je Position denselben Weg wie das Hinzufügen einer Vormerkung. Mit „Gleich
  reservieren“ geht es über `inventory.BookBatch`/`BookInTx` (eine Transaktion, alles oder nichts,
  Bewegungsart `reserve`), geprüft mit `materialGate`/`materialScope`/`materialPlace` (Lagerorte
  nach Abteilungsregel). Fehlbestand einer Position: Voreinstellung „ganzer Vorgang bricht ab“ mit
  Liste der fehlenden Teile; Rückfrage 3.
- Rückbuchung beim Entfernen/Löschen bleibt beim Trigger `pdh_reservation_return`; unverändert.
- „Alles Buchbare im Stamm sichtbar“: Die Reservierungen erscheinen weiter in Reiter Ersatzteile
  des Vorgangs; am Anlagenstamm zeigt der Reiter Summe/Liste der gebuchten Teile (Link in die
  gefilterte Lagerbewegungsliste). Stücklisten selbst haben keine Buchungen, deshalb kein eigener
  „Buchungen“-Reiter, aber Zähler „in n Vorgängen verwendet“ (aus `bom_id` der Vormerkungen).
- Doppelte Übernahme derselben Stückliste in einen Vorgang: Warnung, Mengen werden addiert
  (bestehende Vormerkung desselben Teils/Lagerorts wird erhöht, nicht verdoppelt).
- Einmal-Schlüssel (`pageOnceToken`) für „Gleich reservieren“ gegen Doppelklick.

## 6. Handbuch, Änderungsprotokoll, Design

- `web/templates/help.gohtml`: im Kapitel zu Ersatzteile/Lager neuer Abschnitt „Stücklisten“
  (`.hb-howto`: Stückliste aus Vorgang speichern, in Vorgang übernehmen, an Anlage hängen,
  nicht angelegte Teile). Bei neuer Seite `data-pages` und `helpChapterIDs` prüfen
  (`TestHelpCoversAllPages`, `TestHelpChaptersMatch`). Skizze in `help_figures.gohtml`
  anpassen. Kapitel „Administration“ um das Recht `inventory.bom`.
- `CHANGELOG.md` je Paket unter `### Neu` (Anwendersprache, ein Satz je Punkt); `VERSION` nur
  mit; Fiori und Fluent, hell und dunkel prüfen, Farben nur aus Variablen/`tokens.css`.
- Beide Rahmen (klassisch und neu); neue Funktionen im neuen Rahmen ins Menüband (`ribbon.go`,
  `page_actions.go`), nicht in die Kopfzeile.

## 7. Tests

- Einheit: Mengenfaktor, Zusammenführen doppelter Positionen, CHECK Freitext/Teil, Import-Parser
  (CSV und XLSX, Dezimalkomma, fehlende Spalten).
- Integration (`-tags integration`, frische Datenbank): Speichern aus Vorgang, Übernehmen mit und
  ohne Reservierung, Fehlbestand bricht alles ab (keine halbe Buchung), Teil gelöscht → Position
  wird Freitext, Sicht/Abteilung (fremde Abteilung sieht Stückliste nicht, Admin-Stammabteilung),
  Löschen nur Bereichsadmin, `bom_id` nach Löschen der Stückliste leer.
- Wächter: neue Wege in `gateRules`, Recht in `hierarchy.go` (`TestPermHierarchyCoversAllPermissions`),
  Migration zweimal gegen echte Postgres, `go vet ./...`, `go test ./...`.
- Browserprüfung am Testverbund (Fiori/Fluent, hell/dunkel, 320/390/768/1024/1366 px).

## 8. Paketschnitt (Versionen ab 0.82.310, jeweils die nächste Korrekturversion)

Voraussetzung: Reiter „Meldungen“/„Ersatzteile“ aus `D:\pdh-meldungen` ist auf `main`.

1. **0.82.310 – Stücklisten Grundlage:** Migration 431, Tabellen, Recht `inventory.bom`, Seite
   `Lager → Stücklisten` (Liste, Editor, Freitext-Positionen markiert), Handbuch, Protokoll.
2. **0.82.311 – Im Vorgang:** „Als Stückliste speichern“, „Stückliste übernehmen“ (Vormerkung,
   „Gleich reservieren“), Herkunftshinweis, Freitext-Bedarf im Vorgang.
3. **0.82.312 – An der Anlage:** Reiter Ersatzteile am Anlagenstamm: Stücklisten, verwendete Teile
   als Vorschlag, Bestätigung „Originalteil/Alternativartikel“, Unteranlagen bis „Linie“.
4. **0.82.313 – Import:** Excel/CSV-Import mit Vorschau und Zuordnung zu Teilen.

Jedes Paket: eigener Zweig, Prüfung gegen `origin/main`, Migrationsnummer prüfen, Codex-Prüfung
vor dem Merge.

## 9. Offene Fragen an den Anwender

1. **Zusammenlegen mit der Anlagen-Stückliste (14.12.)?** Empfehlung: ja, eine einzige
   Stücklistenstruktur; die Anlagen-Stückliste ist dann eine Stückliste mit Anlagenverknüpfung
   (Paket 3). Sonst gäbe es zwei Listen mit gleichem Zweck.
2. **Anlagenart:** Soll eine Stückliste auch an eine Anlagenart (z. B. „Pumpe“, „Förderband“)
   hängbar sein, nicht nur an eine einzelne Anlage? Empfehlung: zunächst nur einzelne Anlage und
   Abteilung; Anlagenart erst, wenn der Bestand ein sauberes Artfeld hat.
3. **Fehlbestand beim „Gleich reservieren“:** ganz abbrechen oder verfügbare Positionen
   reservieren und den Rest als Vormerkung lassen? Empfehlung: Rest als Vormerkung lassen, mit
   deutlicher Liste „nicht reserviert“ (im Betrieb ist ein halber Satz besser als keiner).
4. **Wer darf Stücklisten pflegen?** Empfehlung: neues Recht `inventory.bom` für die Rollen mit
   `inventory.edit`; das Übernehmen im Vorgang darf jeder, der dort Material nehmen darf.
5. **Freitext-Teile:** Sollen sie im Vorgang als Bedarf stehen bleiben und beim Abschluss des
   Vorgangs eine Erinnerung „Teil anlegen/zuordnen“ auslösen? Empfehlung: ja, nur als Hinweis
   an Personen mit `inventory.create`, ohne Sperre beim Abschluss.
