# Formulare im Designer freigeben (0.82.476)

Anlass: „kann im Designer keine Formulare freigeben“. Die Zeichenfläche hat keine Taste „Freigeben“; wer als Bearbeiter
einreicht, wird vom Vier-Augen-Prinzip gesperrt, der Grund steht klein in der Tabelle, und „Veröffentlichen“ klingt nach Freigabe.

## Schritte (Tests zuerst)

1. **Weg prüfen:** Einreichen → Freigeben über Dokumentseite, Arbeitsplatz und Menüband hinter der echten Rechteschranke
   (`PermissionGateMiddleware`), Funde beheben. Die Menüband-Tasten „Freigeben“ und „Zurückgeben“ sprangen nur zu einem
   Formular, das meist schon zu sehen ist: Künftig lösen sie es aus (`form-submit` in `pdh-frame.js`).
2. **Einstellung `forms.four_eyes`** (`forms_four_eyes.go`): fehlt oder unlesbar = an. Speichern nur mit dem Kennfeld
   `four_eyes_form`, in einer Transaktion mit dem Verlauf (`record_history`, `forms_settings`).
3. **`Store.SubmitRelease`** (`internal/modules/document/submit_release.go`): Basis festhalten, Zeile sperren, Stand
   vergleichen, `Submit`, `release` – alles in einer Transaktion. Stand = `DraftStamp`: Bearbeitungszeit **und** Fingerabdruck
   der wirksamen Fassung. „edited“ allein genügt nicht: Bei einer Ableitung ändert die Freigabe der Firmenvorlage (und das
   Einreichen samt Zurückgeben) den Inhalt, ohne die Bearbeitungszeit zu ändern.
4. **Route** `POST /documents/{id}/revisions/{rev}/submit-release`, Nachläufer gemeinsam mit `DocumentRelease`.
5. **Tasten** auf der Zeichenfläche und im Arbeitsplatz, grau mit Grund.
6. **Hinweise** auf Dokumentseite, Arbeitsplatz und beim Veröffentlichen.
7. Handbuch, Änderungsprotokoll, VERSION, Übersetzungen.
