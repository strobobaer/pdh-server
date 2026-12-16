# Bauplan: Bilder verkleinern (0.82.127)

Entwurf: `docs/superpowers/specs/2026-12-08-bilder-verkleinern-design.md`.

1. **Skript** `web/static/ui/pdh-image.js` samt Node-Test (`internal/web/testdata/image_dom.js`,
   `image_script_test.go`): Verkleinern, Ausnahmen, Fänger, Grenzen, 413-Text.
2. **Einbindung**: Skript in `ui-scripts` (`frame_shared.gohtml`), Werte `upload` und Texte in `pdh-boot`
   (`uploadBoot`), Übersetzungen en/mk/ro/tr; `data-no-shrink` an den Eigenverkleinerern;
   `uploadFiles` (beide Skripte) und Chat (Einfügen/Ziehen) über `pdhImage`.
3. **Server**: Anhangsdienst mit Anfragegrenze und 413 samt Text (Test).
4. **nginx**: Skript mit `client_max_body_size` (Test mit Git Bash, wenn vorhanden).
5. **Handbuch, CHANGELOG, VERSION 0.82.127**.
6. Tests, Browserprüfung, Schlussprüfung (Claude, Codex).
