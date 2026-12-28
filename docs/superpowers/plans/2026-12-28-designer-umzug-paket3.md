# Designer-Umzug Paket 3 (Sperren, Ableitungen, Seitengestaltungen) – Bauplan

**Ziel:** Der neue Designer öffnet jede Vorlage der gestaltbaren Arten; „nicht darstellbar“ entfällt.

**Spec:** `docs/superpowers/specs/2026-12-27-designer-umzug-design.md` · Version **0.82.465**, keine Migration, keine neuen Rechte.

## Befund am Code

Alter Editor (`?alt=1`, `documents_edit.go`, `document_edit.gohtml`):

| Kann | Wo die Regel liegt |
|---|---|
| Teile sperren (Format, Ausgaben, Dokumentenkopf, Master, Seiten) – nur Firmenvorlage | Handler (`lk.Company`, `lock_form`) |
| Einzelne Inhaltsobjekte sperren – nur Firmenvorlage, sonst bleibt `Lock` wie gespeichert | Handler |
| Ableitung bearbeiten: wirksame Fassung, Gesperrtes ausgegraut, `basrev`-Prüfung | Handler (`docEditEffective`, `docEditSave`) |
| Gesperrtes ablehnen | **Speicher**: `SaveDraft` → `checkDraft` → `CheckLocked` (`inherit.go`, `inherit_store.go`) – gilt für jeden Weg |
| Seitenart kopieren/entfernen, Master je Seite, Master kopieren/entfernen, „Firmenkopf als Master“ | Handler |
| „Alle Seiten drucken“, Kopf/Fuß-Wahl, Dokumentenkopf, Maße | Handler |

Format und Ausgaben ändert auch der alte Editor nicht (nur sperren). Schichtplan, Mails, Folien, Etiketten lassen sich
nicht ableiten; ihre Editoren haben keine Sperren. Ableiten, Veröffentlichen, Ausnahmen, „Erneut prüfen“ liegen auf
`/documents/{id}` (`documents_inherit.go`).

Fallen beim Umzug (aus dem Code gelesen):

1. Der neue Designer vergibt beim Speichern Objektkennungen. An gesperrten Objekten meldet `CheckLocked` dann eine
   Änderung, und Ableitungen bekämen „Basis geändert“ (deshalb heute `docLockGuard`).
2. In Ableitungen würden neue Kennungen an unveränderten Objekten als Abweichung im Overlay landen; die Ableitung
   folgte der Firmenvorlage nicht mehr.
3. `Fill` (Bezug) steht nicht im Overlay: in Ableitungen kommt er immer von der Firmenvorlage.
4. Ein neu gebautes Objekt mit `lock` darf außerhalb der Firmenvorlage nicht entstehen.

## Lösung

- Gemeinsame Regel bleibt `SaveDraft`/`CheckLocked` (nichts kopiert).
- `designKeep` (neu): unveränderte Objekte bleiben **wörtlich** (in Ableitungen alle, sonst die gesperrten); außerhalb
  der Firmenvorlage kommt `Lock` nur vom gespeicherten Objekt derselben Kennung. Damit entfällt `docLockGuard`.
- Die Zeichenfläche schickt unberührte Objekte so zurück, wie sie kamen; gesperrte immer.
- `formSaveIn` bekommt `masters`, `pages[].master`, `locks`, `base_rev` (alles wahlfrei).

## Schritte und Tests

1. **Server: Speichern** (`design_keep.go`, `design_form.go`, `design_doc.go`, `design_draft.go`, `design_migrate.go`,
   `documents_edit.go`, `documents_special.go`, `design_workplace.go`). Integrationstest
   `TestDesignInherit…` (`design_inherit_integration_test.go`): Ableitung öffnen und unverändert speichern (Overlay leer,
   Ausgabe gleich); handgebaute Anfragen gegen jedes gesperrte Teil → 422, Entwurf unverändert; freie Änderung geht;
   `base_rev` veraltet → 409; Firmenvorlage mit Sperren und Ableitung unverändert speichern → Ableitung nicht markiert;
   Sperren setzen nur an der Firmenvorlage; mehrere Master speichern, kopieren, entfernen; Rechte (403 ohne design.edit).
2. **Seite/Boot:** Sperrangaben, Kennungen der festen Objekte, Master-Liste, Firmenkopf-Master. Test über `df-boot`.
3. **Zeichenfläche** (`pdh-designer.js`: `fixed`; `pdh-designer-form.js`: Seitengestaltung, Sperren, ausgegraut).
   Node-Tests in `pdh-designer.test.mjs` und `pdh-designer-form.test.mjs`.
4. **Ableiten und Abgleich im Arbeitsplatz** (`design.gohtml`, Menüband, `documents_inherit.go` mit `back=design`):
   Test für Ableiten, Fehlerweg, „Erneut prüfen“, Link auf Ausnahmen.
5. Widget „Vorlagen in Arbeit“ zeigt auch Ableitungen mit „bitte prüfen“; Handbuch, i18n, CHANGELOG, VERSION.

## Abgleich mit dem Entwurf

| Entwurf | Schritt |
|---|---|
| Teile und Objekte sperren | 1, 3 |
| Ableitungen bearbeiten, Gesperrtes sichtbar/ausgegraut/unveränderbar | 1–3 |
| Abgleich mit neuem Stand wie heute | 1 (wirksame Fassung, `base_rev`), 4 („Erneut prüfen“) |
| „Ableiten“ aus dem Designer, Ausnahmen verlinkt | 4 |
| Seitengestaltung je Seite wählen, kopieren, entfernen, Firmenkopf übernehmen; Kopf/Fuß je Gestaltung | 1, 3 |
| Jede Vorlage öffnet | 1 (fehlende Angaben werden beim Öffnen ergänzt) |
