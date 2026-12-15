# Bilder vor dem Hochladen verkleinern (0.82.127)

Umfang vom Anwender am 08.12.2026 bestätigt („Sollten die Bilder zu groß sein bitte eine Anpassung der
Bilder vorschlagen“ – „Passt“). Hier stehen nur die Einzelheiten. Übergabe:
`docs/superpowers/notes/2026-12-08-bilder-verkleinern-uebergabe.md`.

## 1. Verkleinern im Browser

Ein Skript `web/static/ui/pdh-image.js` (`window.pdhImage`) macht aus großen Fotos kleine:

- Längste Kante höchstens **2560 px**, JPEG mit **Qualität 85 %**, Ausrichtung (EXIF) wird beachtet
  (`createImageBitmap(..., {imageOrientation: 'from-image'})`), GPS und übrige Metadaten fallen weg.
- Unverändert bleiben: PDF und alle anderen Dokumente, GIF und SVG, Bilder **unter 1 MB**.
- Festlegung (Claude): Es werden JPEG, PNG und WebP verkleinert. Ist das Ergebnis nicht kleiner als das
  Original (z. B. ein schon stark komprimiertes Bild), bleibt das Original. Der Name bekommt dann
  nur bei einem verkleinerten Bild die Endung `.jpg`.
- Festlegung (Claude): PNG mit durchsichtigem Grund bekommt einen weißen Grund (JPEG kennt keine
  Durchsichtigkeit).
- Festlegung (Claude): Lässt sich ein Bild nicht lesen (z. B. HEIC in einem Browser ohne Decoder),
  geht das Original unverändert weiter; die Größenprüfung gilt trotzdem.

**Wie es wirkt:** ein Fänger auf Dokumentebene (`change`, Erfassungsphase) für jedes
`<input type=file>`, dessen `accept` leer ist oder Bilder/PDF nennt. Er ersetzt `input.files`
(über `DataTransfer`) durch die verkleinerten Dateien und löst dann `change` noch einmal aus. So
laufen alle bisherigen Aufrufstellen (Anhänge, Fertigstellen-Assistent, Chat, Pflichtenheft-Dateien,
Teile, Bestellungen, Dokumentenansicht …) ohne Umbau. Ausnahmen mit eigener, schärferer Verkleinerung
(1600 px) tragen `data-no-shrink`: Melde-Assistent, Easy-Modus, Lieferschein-Scan, Terminal. Dateien,
die per Einfügen oder Ziehen kommen (Chat), gehen ausdrücklich über `pdhImage.prepare`.
Die App (`strobobaer/pdh-app`) ist nicht Teil dieses Pakets; nur notiert.

## 2. Meldung bei zu großen Dateien

- Grenzen kommen aus dem Datenblock `pdh-boot` (`upload`): je Datei **20 MB** (die Grenze des
  Anhangsdienstes; bisher übersprang er größere Dateien stumm), je Anfrage **60 MB** (nginx erlaubt
  64 MB).
- Festlegung (Claude): Die Grenze „64 MB“ der Übergabe ist die der Anfrage insgesamt; für den
  Anwender zählt die je Datei. Meldung: „Datei zu groß (8,4 MB) – höchstens 20 MB je Datei“ und
  „Zusammen zu groß (…) – höchstens 60 MB auf einmal“. Zu große Dateien werden nicht
  hochgeladen, die übrigen gehen weiter. Die Meldung steht in der Statusleiste
  (`showGlobalError`).
- Antwortet nginx mit 413 (kein JSON), zeigen `uploadFiles` (beide Skripte) denselben Satz statt
  „Unexpected token <“.
- Server: der Anhangsdienst begrenzt die Anfrage (`MaxBytesReader` 64 MB + 1 MB) und antwortet mit
  413 und Klartext, wenn Dateien wegen der Größe übersprungen wurden und nichts gespeichert wurde.
  Übersprungene Dateien neben gespeicherten bleiben im Protokoll (wie bisher).

## 3. nginx

`scripts/configure-pdh-nginx-websockets.sh` setzt zusätzlich `client_max_body_size 64m;` auf
Serverebene vor `location / {`, wenn die PDH-Seite dort noch keine Grenze hat (auch in der Lauf „Nichts zu
tun“, damit ein Neuaufruf auf 202 reicht). Der Update-Agent schreibt seine Seiten mit
`client_max_body_size 0;` (`cmd/update-agent/certs.go`) – dort fehlt nichts.
Festlegung (Claude): Option `--max-body 64m`; vorhandene Grenze auf Serverebene bleibt unverändert.

## 4. Nicht Teil dieses Pakets

HEIC-Wandlung ohne Browser-Decoder, Verkleinern auf dem Server, die App.
