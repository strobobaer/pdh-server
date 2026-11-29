# Abgleich: Kommentare einlesen und Vorlagen (Teil 3)

Bauplan zu Entwurf `docs/superpowers/specs/2026-11-26-abgleich-nachschlagen-design.md`,
Abschnitte 3.7 (Kommentare einlesen) und 3.8 (Vorlage).

Teil 1 (Nachschlagen, Ziel je Zeile, Meldender) und Teil 2 (Zuordnungslisten,
Vorschlag nach dem Namen, Kategorie anlegen) sind umgesetzt. Dieser Teil bringt
die Kommentare aus dem Fremdsystem ins PDH – und die Vorlage, mit der sich ein
Profil für eine Störmeldung mit Anlage, Anlagenteil, Grund, Art und Kommentaren
in einem Schritt aufsetzen lässt.

## 1. Umfang

- Kommentare einer Meldung aus dem Fremdsystem einlesen, mit Verfasser und Zeit,
  jeder genau einmal (Entwurf 3.7).
- Kommentare an der **Störmeldung** sichtbar und schreibbar machen: eigener
  Reiter wie am Ticket (eigene Tabelle, eigene Karte in der Oberfläche).
- Kommentare, die das PDH selbst ins Fremdsystem schreibt, nicht zurücklesen.
- Eine **Vorlage** (Entwurf 3.8), die ein Profil in einem Schritt bestückt.

Nicht in diesem Teil: Kommentare anderer Vorgangsarten (Aufgaben, Wartung, KVP)
und das Ändern oder Löschen eingelesener Kommentare.

## 2. Wo die Kommentare im PDH liegen

Ermittelt am 28.11.2026 am Code, nicht angenommen:

| Vorgang | Tabelle | Anbindung |
| --- | --- | --- |
| Ticket | `ticket_comments (id, ticket_id, user_id, text, created_at)` | `tickets.Service.AddComment` / `AddCommentTx` (`internal/modules/tickets/tickets.go:571/578`) |
| Störung | bis 0.82.73 **keine** eigene Tabelle; Kommentare lagen in `infrastructure_comments` mit `ref_type='fault'` und waren nur in der Anlagen-Historie sichtbar | – |

`fault_comments` und `record_comments` gab es nicht. `infrastructure_comments`
verlangt `infrastructure_id NOT NULL`, `ticket_comments` verlangt
`user_id NOT NULL REFERENCES users(id)` – ein fremder Verfasser ist beides nicht.

**Entscheidung (Anwender 28.11.2026):** Störungen bekommen eine echte
Kommentarfunktion – neue Tabelle `fault_comments`, Reiter an der Störmeldung,
dieselbe Kommentar-Karte wie am Ticket. Migration 231.

## 3. Datenbank

### 3.1 `sync_comment_imports` (Migration 230)

Merkt sich, welcher Fremd-Kommentar schon im PDH steht.

```sql
CREATE TABLE IF NOT EXISTS sync_comment_imports (
    id          UUID PRIMARY KEY,
    profile_id  UUID NOT NULL REFERENCES sync_profiles(id) ON DELETE CASCADE,
    link_id     UUID NOT NULL REFERENCES sync_links(id)    ON DELETE CASCADE,
    comment_key TEXT NOT NULL,
    comment_id  TEXT,
    imported_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (link_id, comment_key)
);
```

`comment_id` bleibt zunächst leer: Der Eintrag wird **vor** dem Schreiben des
PDH-Kommentars beansprucht und danach mit der Kennung des entstandenen
Kommentars gefüllt. So kann kein Lauf denselben Kommentar zweimal anlegen.

### 3.2 `fault_comments` (Migration 231)

```sql
CREATE TABLE IF NOT EXISTS fault_comments (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fault_id   UUID NOT NULL REFERENCES faults(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id),
    text       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

Dazu ein Auslöser, der den Kommentar in die Warteliste des Abgleichs legt
(`sync_outbox`, Art `comment`) – nur wenn an der Störung eine Verknüpfung hängt
und `pdh.sync_origin` nicht gesetzt ist. Vorbild ist `pdh_sync_enqueue` aus
Migration 158; eine eigene Funktion `pdh_sync_fault_comment()`, weil die
vorhandene `NEW.ticket_id` liest und Migration 158 unveränderlich ist.

Fehler beim Eintragen in die Warteliste halten den Kommentar nicht auf:
`EXCEPTION WHEN OTHERS` → `RAISE WARNING`, wie in 158.

## 4. Fremde Seite: Kommentare lesen

### 4.1 Dialekt

`Dialect` bekommt eine Methode:

```go
SelectComments(child *TableInfo, ct *CommentTable, keys []string) (Stmt, error)
```

Ein Aufruf je **Seite** mit allen Nummern der Seite – nicht je Zeile
(Entwurf 3.9, Anwender 26.11.2026: „der Datenimport muss auch schnell
durchgehen“). Umgesetzt in `dialect_mssql.go`: Fremdschlüsselspalte als Text
verglichen (`CAST(... AS nvarchar(4000))`), damit Zahl und Text passen; `ORDER BY`
auf die Zeitspalte, wenn es eine gibt.

### 4.2 Lesen und Aufbereiten

`comments_in.go`:

- `ImportedComment{Key, ForeignKey, Text, Author, At, AtOK}`
- `CommentRows(child, ct, loc, rows)` – rein, ohne Datenbank: Text getrimmt,
  leere Zeilen übersprungen, Verfasser/Zeit aus den gewählten Spalten, Schlüssel
  gebildet.
- `ReadComments(ctx, f, d, child, ct, keys, loc)` – ein `Query` je Seite.

**Schlüssel je Kommentar:** Spalten aus `child.UniqueKeys[0]` über `EncodeKey`,
sonst ein Prüfwert `pruefwert:<sha256>` über Text, Verfasser und Zeit. Gleicher
Inhalt ergibt denselben Schlüssel, anderer Inhalt einen anderen.

## 5. Übernehmen

### 5.1 Speicher (`comments_store.go`)

- `ClaimCommentImport` – `INSERT … ON CONFLICT (link_id, comment_key) DO NOTHING`;
  `RowsAffected() == 0` heißt „war schon da“.
- `FinishCommentImport` – setzt `comment_id` (NULL, wenn leer).
- `ReleaseCommentImport` – löscht den Anspruch, damit der nächste Lauf es erneut
  versucht.
- `LinksForKeys` – Verknüpfungen einer Seite in einer Abfrage (Nummer →
  `*Link`), damit zu jedem Kommentar die `link_id` feststeht.

Bewusste Reihenfolge: **erst beanspruchen, dann schreiben.** Scheitert das
Schreiben, wird der Anspruch freigegeben. So geht im Zweifel ein Kommentar
verloren statt doppelt zu erscheinen.

### 5.2 Ziel (`target.go`)

`Target.AddImportedComment(ctx, id, text, author string, at time.Time, systemUser string) (commentID string, err error)`

- Ticket → `ticket_comments`, Störung → `fault_comments`.
- Verfasser als Text voran: `author + ": " + text`; `user_id` ist
  `Inbound.SystemUser`, weil ein fremder Verfasser kein PDH-Benutzer ist.
- Zeit aus dem Fremdsystem, sonst `now()`.
- In einer Transaktion mit `SET LOCAL pdh.sync_origin = '1'` – der Auslöser legt
  den eingelesenen Kommentar dann **nicht** wieder in die Warteliste
  (keine Rückkopplung).

### 5.3 Ablauf im Lauf (`comments_run.go`, `inbound.go`)

`(*inboundRun).importComments(ctx, f, rows)` läuft je Seite, nach dem Auflösen der
Nachschlagewerte, solange nicht `Dry`:

1. Nichts tun, wenn das Profil keine Kommentartabelle hat, der Lauf angehalten
   ist oder der Schlüssel nicht aus genau einer Spalte besteht.
2. `Describe` der Kommentartabelle einmal je Lauf (Fehler ⇒ Hinweis, Lauf läuft
   weiter).
3. Nummern der Seite sammeln (`pageCommentKeys`), Verknüpfungen holen,
   Kommentare lesen.
4. Je Kommentar: eigenen Verfasser `PDH` überspringen; beanspruchen; schreiben;
   abschließen – oder freigeben und einen Hinweis vermerken.

Am Ende nennt der Lauf „%d Kommentar(e) aus dem Fremdsystem übernommen“.
Ein Trockenlauf schreibt nichts.

## 6. Oberfläche

- `web/templates/fault_detail.gohtml`: Reiter **Kommentare** und Karte
  (`record-comments-slot` mit `Module "fault"`), wie am Ticket.
- `internal/web/record_comments.go`: `commentModules` bekommt `"fault"` →
  `faults` / `fault_comments` / `fault_id`, schreibt direkt
  `INSERT INTO fault_comments (fault_id, user_id, text)`.

Wer die Störung sehen darf, darf kommentieren – kein neues Recht (wie am
Ticket). Eingelesene Kommentare sind unveränderlich wie geschriebene.

## 7. Vorlage (Entwurf 3.8)

Beim Anlegen eines Profils lässt sich die Vorlage **„Störmeldung mit Anlage,
Anlagenteil, Grund, Art und Kommentaren“** wählen (`template=sturmeldung`).

Was sie tut:

- Sie setzt das **Ziel** auf Störmeldung – auch wenn im Formular „Ticket“
  gewählt war; die Rückmeldung nennt die angelegte Vorlage.
- Sie merkt sich die Vorlage am Profil (Migration 232,
  `sync_profiles.template`, `extsync.TemplateFault`). Damit stellt der Schritt
  **Quelle** die vier üblichen Nachschlagetabellen als Zeilen bereit – Anlage,
  Anlagenteil, Grund, Art (`syncLookupsView`, `TemplateLookupLabels`) –, solange
  noch keine gespeichert ist. Gewählt werden dort nur noch Tabelle und Spalten.
- Der Hinweis über der Karte nennt dasselbe und sagt, dass die Kommentartabelle
  im Schritt Zuordnungen eingetragen wird.

Warum die Zeilen im Formular stehen und nicht in der Datenbank: Ein
Nachschlage-Eintrag braucht eine Spalte der Quelle und eine Tabelle. Eine Zeile
ohne beides wäre ungültig und würde beim nächsten Speichern verworfen
(`syncLookupsFromForm` überspringt Zeilen, in denen alle vier Angaben fehlen,
`ReplaceLookups` ersetzt die Liste vollständig). Die vorbereitete Bezeichnung
allein gilt als leere Zeile – sie verschwindet also folgenlos, wenn nichts
gewählt wird.

Die Vorlage ist **kein** Scharfschalten: Nach dem Anlegen steht das Profil wie
nach dem Assistenten auf Entwurf, und ein Trockenlauf entscheidet weiter.

## 8. Grenzen

- Kommentare werden nur **hereingelesen**. Änderungen und Löschungen im
  Fremdsystem wirken nicht auf bereits übernommene Kommentare.
- Der Verfasser steht als Text im Kommentar; als PDH-Benutzer erscheint der
  Systembenutzer des Abgleichs.
- Ohne Zeitspalte im Fremdsystem steht der Kommentar ohne Zeit – das PDH erfindet
  keine.
- Ein Kommentar, dessen Meldung nicht verknüpft ist, wird übergangen.
- Kommentare anderer Vorgangsarten (Aufgaben, Wartung, KVP) bleiben außen vor.

## 9. Prüfungen

- `comments_in_test.go`: Text/Verfasser/Zeit, leerer Text entfällt, Schlüssel aus
  dem Zeilenschlüssel bzw. Prüfwert (gleicher Inhalt gleich, anderer anders),
  eine Abfrage je Seite, nichts ohne Kommentartabelle, Nummern je Seite einmal.
- `comments_dialect_test.go`: Form des erzeugten SQL (Textvergleich des
  Fremdschlüssels, `ORDER BY` der Zeit, Fehler ohne Nummern und bei unbekannter
  Spalte).
- `internal/web`: Kommentar-Karte an der Störmeldung vorhanden, Reiter schaltet
  um; `sync_lookups_template_test.go` prüft die vorbereiteten Zeilen der Vorlage
  (mit Vorlage vier Bezeichnungen, ohne Vorlage leer, mit gespeicherten Zeilen
  keine Vorbereitung).
- Dazu `go build ./...`, `go vet ./...` und die Pakettests.

## 10. Doku

- `CHANGELOG.md` 0.82.74, `VERSION`.
- `web/templates/help.gohtml`: Abschnitt „Kommentare mitlesen“ im Kapitel
  Abgleich; Abschnitt „Kommentare an der Störmeldung“ im Kapitel Störungen.
- `migrations/checksums.txt` für 230, 231 und 232.
