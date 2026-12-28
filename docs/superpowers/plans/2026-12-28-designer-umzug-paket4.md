# Designer-Umzug Paket 4: Hoch- und Querformat, mitgelieferte Vorlagen (0.82.470)

Entwurf: `docs/superpowers/specs/2026-12-27-designer-umzug-design.md`, Abschnitt „Paket 4“. Setzt auf Paket 3 (0.82.465) auf.

## Schritte (je Schritt ein Commit, Tests zuerst)

1. **Heutigen Stand festhalten** – Prüfsummen je Seite über alle mitgelieferten Vorlagen und Testvorlagen
   (Dokumentenkopf, mehrere Seiten und Gestaltungen, Wiederholbereich, eigener/firmenweiter Kopf), vor jeder Änderung.
2. **Breite nach Format** – `pageTemplate` nimmt die Breite des Formats statt fest 210 mm. Erlaubte Formate: Protokolle,
   Scheine und Ausfüllformular zusätzlich A4 quer, Schichtplan zusätzlich A4 hoch.
3. **Umrechnen** – `document.Reformat`: Lage und Breite (auch Tabellenspalten) im Verhältnis der nutzbaren Breiten; Höhen,
   Kennungen, Reihenfolge, Ebenen und Sperren bleiben; nichts ragt über den Rand. Gleiche Rechnung in der Zeichenfläche,
   beide gegen dieselben Beispiele geprüft.
4. **Mitgelieferte Vorlagen** – `EnsureShippedTemplates`: je Art und Richtung eine Vorlage, wenn es keine gibt.
   Merker je Platz in `app_settings` (keine Migration), Sperre in der Datenbank gegen zwei Server gleichzeitig.
   Freigegeben, nicht Standard.
5. **Designer** – Auswahl „Format“ in den Eigenschaften der Seite; Firmenkopf der passenden Richtung; Ableitungen:
   Format gesperrt → Auswahl gesperrt mit Grund; Format frei, aber gesperrte Objekte passen nicht → abgelehnt mit Grund.
6. **Schichtplan A4 hoch** – Zeichner, Word/Excel, Vorschau, Designer, alter Editor, Druckfenster.
7. **Etiketten hochkant** – eigene Größen mit vertauschten Seiten; mitgelieferte Vorlagen je Art hoch und quer.
8. **Handbuch, Skizzen, Änderungsprotokoll, Übersetzungen**, Gesamtprüfung.

## Festlegungen

- „Vorhanden“ heißt: eine freigegebene, nicht ausgeblendete Firmenvorlage der Art in dieser Richtung. Dann wird nur der
  Merker gesetzt. Ist der Merker da, wird nie wieder angelegt (auch nach Umbenennen oder Löschen).
- Der Schichtplan bleibt bei „A4 hoch“ derselbe Zeichner mit schmaler Beschriftungsspalte; A4/A3 quer bleiben Byte für Byte.
- Keine Mails, keine Folien hochkant. Keine neuen Rechte: Format wählen gehört zu „gestalten“.
