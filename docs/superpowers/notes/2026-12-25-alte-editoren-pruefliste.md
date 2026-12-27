# Prüfliste: alte Editoren und `label_templates` entfernen (25.12.2026, Stand 0.82.419)

**Ergebnis: noch nicht entfernen.** Der alte Editor für Formulare und Protokolle kann Dinge, die der neue Designer
nicht kann. Bei den Etiketten fehlt wenig. Entfernt, gelöscht oder umgebaut wurde nichts.

## 1. Was heute alt ist

| Alter Weg | Seite | Schalter | Wer führt hin |
|---|---|---|---|
| Etiketten-Editor | `/labels/designer/{id}?alt=1` (`label_designer.gohtml`, Speichern `…/save`) | `forms.fallback.label_editor` | „Alter Editor“ (Designer, Baum, Arbeitsplatz); automatisch ohne Recht `design.edit` |
| Tabellen-Editor (Protokoll, Schein, Ausfüllformular) | `/documents/{id}/revisions/{rev}/edit?alt=1` (`document_edit.gohtml`) | `forms.fallback.protocol_editor`, `forms.fallback.form_editor` | wie oben; automatisch bei Ableitungen, mehreren Mastern, fehlendem `design.edit` |
| Schichtplan- und Mail-Formular | dieselbe Adresse (`document_special.gohtml`) | `forms.fallback.protocol_editor` | wie oben |
| Etiketten aus alter Tabelle | Tabelle `label_templates` | `forms.fallback.labels` | Liste, Designer und alle Druckwege lesen und schreiben dann die alte Tabelle |
| Ausgaben mit fest eingebauten Vorlagen | keine eigene Seite | `forms.fallback.protocols`, `.special`, `.slides`, `.issue`, `.work`, `.inspection` | Erzeugung von Protokollen, Scheinen, Mails, Folien. Das sind keine Editoren. |

**Keine alten Editoren, sie müssen bleiben:**

- `/labels/designer` (Vorlagenliste): Nur hier kann man Etikettenvorlagen **anlegen, kopieren, umbenennen, löschen,
  als Standard setzen** und die Vorgabe je Größe aufheben. Der Arbeitsplatz `/design` kann das nicht.
- `/documents` (Formularverwaltung): neue Dokumente, Revisionen, Freigabe, Ableitungen.
- `/terminal-slides` (Infobildschirm): Bild-, Text-, Statistik-, Grafana-, Web- und Planfolien, Reihenfolge,
  Anzeigezeiten, Freigabe für den Schoner. Der Designer gestaltet nur die „Eigene Folie“.
- Die Zeichner in `label_designer.go` (Zebra, DYMO, PDF, Browser): Der neue Weg benutzt sie auch.

**Alle Stellen mit `label_templates`:** `label_templates.go` (alle `…Legacy`-Funktionen), `label_docs.go`
(`EnsureLabelDocuments`, `labelsPending`, `labelsLegacy`), `label_templates_web.go` (`LabelDesignerLegacyWeb`),
`design_migrate.go` (Zähler und Übernahme), `documents.go` (Einstellungsseite und Übernahme beim Start),
`design_label.go`, Migration 320 (Anlage) und 410 (Kommentar), vier Sprachdateien, die Tests
`label_docs_integration_test.go`, `label_templates_migration_integration_test.go`,
`label_templates_store_integration_test.go`.

## 2. Kann der neue Designer dasselbe?

### Etiketten

| Fähigkeit | Neu? | Beleg |
|---|---|---|
| Alle Felder, Sichtbarkeit, Lage, Größe, Schrift, Präfix, Zeichenzahl | ja | `TestLabelDocumentRoundTripKeepsEveryField`, Browser |
| Freitext, Linie, Kasten, Barcode, Drehung | ja, mehr als alt | `TestLabelDocRoundTripExtras`, `TestLabelRotatedExtrasOutputs` |
| Ausgabe Zebra, DYMO, PDF unverändert | ja | `TestLabelDocumentEqualsLegacyOutput`, `TestLabelOutputsGolden` |
| Übernahme vorhandener Vorlagen (4 Arten, A4, eigene Größe, Standard, Vorgabe) | ja | `TestAltEditorenUebernahmeJeArt`, `TestLabelDocEnsureFromTable` |
| Rechte (`forms.labels` + `design.edit`) | ja | `TestDesignLabelPages`, `TestLabelDocMigrationRights` |
| Druck aus den Datensätzen (Lagerteil, Kanban) | ja | `TestLabelTemplatePrint`, `TestLabelTemplateKanban`, Browser (Lagerteil) |
| Größe auf **A4-Bogen** umstellen | ja (seit 0.82.460) | `TestAltEditorenA4BogenAufZeichenflaeche` |
| Feinschritt mit den Pfeiltasten (alt 0,1 mm) | ja (seit 0.82.460) | `pdh-designer-label.test.mjs` |

Nicht geprüft: echter Druck an Zebra und DYMO, Netzwerkdrucker, Druckbild auf Papier, Handy und Touch.

### Formulare, Protokolle, Scheine, Schichtplan, Mails

| Fähigkeit des alten Editors | Neu? |
|---|---|
| Objekte, Seiten, Kopf, Fuß, Tabellen, Eingabefelder, Bezug, Bedingungen | ja (Tests `Design*`, `DocumentEditor*`) |
| Schichtplan-Einstellungen, Mailtext | ja |
| **Teile für Ableitungen sperren** (auch einzelne Objekte) | **nein** |
| **Ableitung der Firmenvorlage bearbeiten** | **nein** |
| **Master kopieren/entfernen, „Firmenkopf als Master“**, verschiedene Master je Seitenart | **nein** |
| Seitenart **kopieren** | ja (seit 0.82.460) |

## 3. Gefundene Fehler (nur gemeldet, nicht behoben)

Stand 0.82.460: Fehler 2 und 4 sind behoben.

1. **Sperren werden unerreichbar.** Ist „Alte Editoren ausblenden“ an, führt `?alt=1` zurück in den Designer. Sperren,
   Master und Firmenkopf kann man dann nicht mehr einstellen. Der Schalter lässt sich einschalten, obwohl noch keine
   Ableitung besteht. Im Browser bestätigt.
2. **„Alter Editor“ trotz Ausblenden im Baum** der Zeichenfläche (neuer Rahmen). Ein Klick führt nur zurück.
   Ursache: `design_workplace.go`, Zeile 261, `designRow(…, false)`.
3. **Menügruppe „Alte Editoren“ bleibt** im Arbeitsplatz auch nach dem Ausblenden
   (`TestAltEditorenMenuebandTrotzAusblenden`). Sie zeigt auf die Listen, die man noch braucht; nur der Name stört.
4. **A4-Vorlage zeigt „Eigene Größe“** auf der neuen Zeichenfläche, und A4 lässt sich dort nicht wählen. Die Größe
   bleibt beim Speichern erhalten.
5. **Vorlagen aus dem Rückfall gehen verloren.** Wer mit „Etiketten mit den alten Vorlagen drucken“ eine Vorlage
   anlegt oder ändert, findet das nach dem Ausschalten nicht mehr. Es gibt keine Meldung
   (`TestAltEditorenRueckfallVorlageBleibtZurueck`).
6. **Alter Etiketten-Editor zeigt neue Objekte falsch:** „(xtext)“, „(line)“, „(barcode)“ statt des Inhalts; von zwei
   Linien lässt sich nur die erste wählen. Speichern behält sie. Betrifft nur den Rückweg.

## 4. Bitte selbst ansehen

Auf dem produktiven Server. Nichts davon löscht etwas, außer Schritt 4 sagt es.

- [ ] **1.** Verwaltung → Formulare → Einstellungen: Ist irgendein Rückfall-Haken gesetzt? Wenn ja, notieren, warum.
- [ ] **2.** War „Etiketten mit den alten Vorlagen drucken“ jemals an? Wenn ja, Bescheid sagen (Fehler 5).
- [ ] **3.** Design → Arbeitsplatz → „Alte Vorlagen übernehmen“: Steht bei jeder Art „0“ unter „bleiben im alten Weg“?
      Sonst die Namen und Gründe notieren. Entstandene Entwürfe prüfen und freigeben.
- [ ] **4.** Von jeder Etikettenart (Lagerplatz, Anlage, IT, Kanban) ein Etikett auf dem echten Drucker drucken und mit
      einem alten vergleichen (Zebra, DYMO, A4-Bogen).
- [ ] **5.** Eine Vorlage in der neuen Zeichenfläche ändern, speichern, drucken. Passt das Ergebnis?
- [ ] **6.** Ein Wartungsprotokoll, einen Schein, den Schichtplan als PDF und eine Testmail erzeugen.
- [ ] **7.** Entscheiden: Braucht ihr **Abteilungs-Ableitungen, Sperren, mehrere Master oder den Firmenkopf**?
      Wenn ja: erst in den neuen Designer einbauen. Wenn nein: sagen, dass diese Funktionen wegfallen dürfen.
- [ ] **8.** Bis dahin den Haken „Alte Editoren ausblenden“ **nicht** setzen (Fehler 1).

## 5. Was beim Entfernen zu tun wäre

**Vorher bauen:** Sperren, Ableitungen, Master/Firmenkopf im Designer; Fehler 1 und 3 beheben.

**Vorher prüfen** (je Server, nur lesend): Vorlagen in der alten Tabelle, zu denen es kein Dokument gibt, oder die
jünger sind als ihr Dokument:

```sql
SELECT t.kind, t.name, t.updated_at, d.updated_at AS dokument
FROM label_templates t
LEFT JOIN documents d ON d.kind = 'label.' || t.kind AND lower(d.name) = lower(t.name) AND d.archived_at IS NULL
WHERE d.id IS NULL OR t.updated_at > d.updated_at;
```

Umbenannte oder gelöschte Vorlagen erscheinen hier auch; das von Hand ansehen.

**Stufe 1 – nur Etiketten-Editor:** `label_designer.gohtml`, `LabelDesignerPage` (Adresse als Weiterleitung behalten:
Liste, Vorschau, Dokumentseite, Kanban verweisen darauf), `LabelTemplateSaveWeb`, `…/save`, Schalter
`label_editor`, „Alter Editor“-Verweise, `pageTemplateDefs` („label-editor“), Goldens/Tests
(`TestLabelDesignerAndLabelsPageRender`, `TestDesignLabelPages`). Wer nur `forms.labels` ohne `design.edit` hat,
braucht vorher `design.edit` (Migration 438 hat das bisherigen Inhabern gegeben; später vergebene Rechte prüfen).

**Stufe 2 – alte Tabelle:** alle `…Legacy`-Funktionen, Verteiler in `label_templates.go`, `forms.fallback.labels`,
`EnsureLabelDocuments`/`labelsPending`, Zweig in `design_migrate.go`, Sprachtexte. Die Tabelle erst **eine Version
später** mit einer neuen Migration löschen (320 und 410 bleiben unverändert). Sicherungen und Verbund beachten:
Ein Server, der die Übernahme nie ausgeführt hat, darf die Tabelle nicht verlieren.

**Stufe 3 – Tabellen-Editor:** `DocumentEdit`, `document_edit.gohtml`, `document_special.gohtml`, `pdh-docedit.*`,
Schalter `protocol_editor` und `form_editor`, `docDesignable`-Sperren, `design_migrate` samt Schalter
`design.hide_old_editors`.

In jeder Stufe: Handbuch (Kapitel Dokumente/Design und Etiketten), Änderungsprotokoll, Übersetzungen.

## 6. Wie geprüft wurde

- `go test` für `internal/modules/document` und `internal/core/rbac`, Web-Tests ohne Datenbank: grün.
- Integrationstests gezielt (Etiketten, Design, Kanban, Folien, Dokumente, Scheine, Protokoll): 178 bestanden,
  einer (`TestDocumentSpecialIntegration`) scheiterte an Resten eines früheren Laufs und ist auf frischer Datenbank
  grün. Ein erster breiter Lauf brach ab (zwei Läufe auf derselben leeren Datenbank, danach Zeitüberschreitung);
  er zählt nicht. Der volle Web-Lauf wurde nicht gemacht.
- Browser (Edge) an einer lokalen Testinstanz: Etikett anlegen, gestalten, speichern, alter Editor, Druckansicht
  Lagerteil, neues Ausfüllformular, Übernahme, Ausblenden, neuer Rahmen. Keine Skriptfehler. Nicht geprüft:
  Fluent, dunkel, andere Breiten, Folien-Zeichenfläche, Schichtplan/Mail im Browser, Ableitung im Browser.
