# Bauplan: Zentraler Etiketten-Designer (0.82.185)

Entwurf: `docs/superpowers/specs/2026-12-14-etiketten-designer-design.md` (bestätigt).
Branch `feature/etiketten-designer-bau`. Test zuerst, je Aufgabe ein Commit.

## Festlegungen beim Bau

- Tabelle `label_templates` (Migration 320): `kind` part|asset|it|kanban, `name` (je Art eindeutig ohne
  Groß/Klein), `size_key` (festes Format, sonst ''), `width_mm`/`height_mm`, `elements` (JSON wie
  `labelElement`), `is_default` (höchstens eine je Art), `size_default` (Vorgabe je Art und Größe, nur
  aus der Übernahme). Alte Einträge `label_layout:<Größe>` bleiben in `app_settings` (Rückfall), werden aber
  nicht mehr gelesen.
- Auswahl beim Drucken (`tpl`, je Art; bei Anlage+IT `tpl_asset`/`tpl_it`): gewählte Vorlage > `std`
  (mitgeliefert) > Standardvorlage der Art > Vorgabe der Größe > mitgeliefert. Gilt eine Vorlage bei anderer
  Größe, wird sie maßstäblich umgerechnet.
- Recht `labels.design` nur überall; Löschen zusätzlich Bereichsadministrator der Art
  (`inventory.admin` Lagerplatz/Kanban, `infrastructure.admin` Anlage, `it.admin` IT), ebenfalls überall.
  „Vorgabe aufheben“ (statt des alten Knopfs „Standard“) braucht nur `labels.design`.
- Seiten: `/labels/designer` (Liste), `/labels/designer/{id}` (Bearbeiten); `/inventory/labels/designer`
  leitet weiter.

## Aufgaben

1. **Migration, Recht, Übernahme** – `migrations/320_label_templates.up.sql`, `checksums.txt`,
   `rbac`-Anzeige. Test `label_templates_migration_integration_test.go`: Layouts werden Vorlagen (auch
   kaputtes JSON bricht nichts ab), Recht für bisher Berechtigte (Rolle, Einzelrecht, Verbot), wiederholbar.
2. **Felder, Ausgangslayouts, Maßstab** – `label_fields.go`: `labelFieldsFor(kind)`,
   `defaultKindLayout(kind, size)`, `sanitizeFor(kind, size)`, `scaleLayout(layout, from, to)`,
   `labelSizeFor(key, w, h)`, Steuerzeichen-Filter. Test `label_fields_test.go`.
3. **Speicher und Auswahl** – `label_templates.go`: list/get/create/copy/rename/save/setDefault/
   clearSizeDefault/delete; rein: `resolveLabelChoice(list, kind, tpl, sizeKey)`. Tests rein und mit DB.
4. **Designer-Seiten** – `label_templates_web.go`, `web/templates/label_templates.gohtml`,
   `label_designer.gohtml`; Rechte, Gate-Regeln, Menü (`nav.go`), Menüband Lager/Anlagen/IT,
   Seitenvorlagen. Tests Rechte/Render.
5. **Druckwege** (erst nach Merge von `feature/erledigt-leitstand-etikett`) – Auswahl „Vorlage“ in
   `labels.gohtml`; Browser/PDF/ZPL/DYMO für Lagerplatz (Feld Anlage), Anlage, IT. Test: ohne Vorlage
   Ausgabe unverändert (Vergleich HTML/ZPL/DYMO/PDF gegen Stand vor der Änderung).
6. **Kanban** – Druckansicht mit Vorlage, A4 oder ein Etikett je Karte, Direktdruck Zebra/DYMO
   (`printers.use`), Warnung bei kleinerem Druckeretikett.
7. **Handbuch, CHANGELOG, VERSION, Übersetzungen**, Browserprüfung, Zusatzprüfung.
