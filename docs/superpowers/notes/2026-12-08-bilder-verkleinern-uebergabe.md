# Übergabe: Bilder vor dem Hochladen verkleinern – Start in neuer Sitzung

Stand 08.12.2026, `main` 0.82.126 (`df7e3b75`). Arbeitsordner `D:/pdh-bilder`, Branch
`feature/bilder-verkleinern` (noch kein Code).

## Anlass (Anwender 08.12.2026, wörtlich)

„Ich kann keine Bilder mehr als Dokument hinterlegen es kommt eine Fehlermeldung. Sollten die
Bilder zu groß sein bitte eine Anpassung der Bilder vorschlagen“ – auf den Vorschlag unten: „Passt“.

## Befund auf 10.10.0.202 (nur gelesen)

- `/etc/nginx/sites-enabled/pdh`: `client_max_body_size 200m` nur in `location ^~ /n8n/` und
  `/pgadmin/` (Zeilen 38, 53), **nicht** in `location /` → nginx-Vorgabe 1 MB, Handyfotos (2–6 MB)
  bekommen 413, bevor das PDH sie sieht (im PDH-Protokoll keine Fehler).
- Vermutlich seit 25.11. (AGENTS 27): im Haus und über den Tunnel läuft alles über nginx 443.
- Sofort-Hilfe dem Anwender genannt (er führt sie selbst aus, `sudo` mit Kennwort):
  `client_max_body_size 64m;` nach `listen [::]:443 ssl;`, Sicherung
  `/root/nginx-pdh.bak-20261208`. Ob er es getan hat, in der neuen Sitzung nur lesend prüfen
  (`grep -n client_max_body_size /etc/nginx/sites-enabled/pdh`).
- Die Zeilen 38/53 stammen aus `scripts/configure-pdh-nginx-websockets.sh:118`.

## Bestätigter Umfang („Passt“)

1. **Fotos im Browser vor dem Hochladen verkleinern:** längste Kante höchstens **2560 px**, JPEG
   **Qualität 85 %**, Ausrichtung (EXIF) beachten, GPS und übrige Metadaten fallen weg. PDFs und
   andere Dokumente unverändert; Bilder unter 1 MB unverändert. Überall, wo hochgeladen wird:
   Anhänge (`internal/modules/attachments`), Fertigstellen-Assistent (`completion.go`), Chat
   (`chat_actions.go`), Pflichtenhefte (`infra_obligation_files.go`, `infra_obligations.go`),
   weitere Stellen mit `ParseMultipartForm`/`input type=file` suchen; die App
   (`strobobaer/pdh-app`) nur notieren, nicht in diesem Paket.
2. **Klare Meldung** bei zu großen Dateien, z. B. „Datei zu groß (8,4 MB) – höchstens 64 MB“,
   auch wenn nginx mit 413 antwortet (die Antwort kommt dann nicht vom PDH).
3. **nginx-Grenze im Einrichtungs-Skript** für die ganze PDH-Seite (`location /`), damit sie nach
   einer Neueinrichtung nicht fehlt; prüfen, ob der Update-Agent die Seite selbst schreibt
   (`cmd/update-agent/certs.go`) und dort ebenso.

## Ablauf in der neuen Sitzung

Kleiner Entwurf (dieser Umfang ist bestätigt, offen sind nur Einzelheiten) → Bauplan → bauen
(Skript in `web/static/ui/`, keine Vorlagen-Syntax dort; Texte über `pdhT`/i18n in allen
Katalogen) → Handbuch (Abschnitt zu Anhängen/Fotos) und CHANGELOG (nächste Korrekturversion,
heute 0.82.127, falls frei) → Tests, Schlussprüfung Claude + Codex → Merge, Testverbund,
Browserabnahme mit einem großen Testfoto. 202 spielt der Anwender ein.
