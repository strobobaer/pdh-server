# Entwurf: Anhänge nur mit Anmeldung (`/uploads` schützen) (19.12.2026)

Stand: **Entwurf, vom Anwender am 19.12.2026 bestätigt („Passt“); gebaut als Sicherheitspaket 7 (0.82.279).** Branch `docs/uploads-anmeldung`, Grundlage `main`
`fcfc9617` (0.82.274). Versionen (ab 0.82.279) und Migrationen (ab 421) sind Platzhalter und werden beim Merge
gegen `main` neu vergeben. Gehört zur Reihe der Sicherheitspakete (AGENTS.md Punkt 106: „Das Sicherheitsaudit
gehört zur Reihe der Sicherheitspakete“). Wunsch des Anwenders: **Anhänge nur mit Anmeldung und mit Sichtprüfung
je Datei** (in AGENTS.md seit 19.11.2026 als „Vorschlag für später“ vermerkt).

## 1. Worum es geht – in drei Sätzen

Jede Datei, die im PDH hochgeladen oder erzeugt wird (Fotos an Störungen, Wartungsprotokolle, Datenblätter,
Teilebilder …), liegt im Ordner `uploads` und ist heute unter `https://<pdh>/uploads/…` **ohne Anmeldung**
abrufbar. Wer eine solche Adresse einmal gesehen, kopiert oder weitergeleitet bekommen hat, kann die Datei **für
immer** öffnen – auch nach dem Abmelden, nach Entzug der Rechte, aus einer fremden Abteilung oder bei Anlagen im
Bau. Dieser Entwurf macht daraus: **Datei nur mit Anmeldung und nur, wenn die Person den Datensatz sehen darf, an
dem die Datei hängt** – die Adressen bleiben dabei gleich.

## 2. Kurzfassung der Empfehlung

- **Adressen bleiben `/uploads/…`** (kein Umbenennen, kein Umzug von Dateien). Alte Links in Mails, Chat,
  Beschreibungen und Einstellungen funktionieren weiter – nach der Anmeldung.
- Der Weg `/uploads/*` prüft künftig je Abruf: **Welche Art Datei ist das?** (öffentlich, an einem Datensatz,
  persönlich, verwaist) und **darf diese Person sie sehen?** – mit **denselben Prüfungen wie die Detailseite** des
  Datensatzes, keine neue Parallelregel.
- **Öffentlich bleiben nur** die Firmenlogos (Anmeldeseite, Easy-Modus, Mail-Kopf) und die Bilder der
  M365-Signaturen (Empfänger externer Mails laden sie).
- **Einführung in zwei Stufen wie bei CSP:** erst „nur melden“ (alles geht wie bisher, aber jeder Abruf, der
  künftig abgewiesen würde, wird gezählt und auf Verwaltung → Server → Security angezeigt), dann „durchsetzen“.
  Ein Rückfallschalter bleibt.
- Verbraucher ohne Browser-Anmeldung (Leitstand-Gäste) bekommen einen **eigenen, geprüften Weg**; signierte
  Kurzzeit-Adressen (Variante B) werden **nicht jetzt** gebaut, sondern erst, wenn die PDH-App Dateien braucht.
- Vier Teilpakete, das erste ändert für Anwender nichts sichtbar (nur Zählen, Kopfzeilen, Index).

## 3. Bestandsaufnahme (am Code gelesen, 19.12.2026)

### 3.1 Wie `/uploads` heute ausgeliefert wird

| Stelle | Befund |
|---|---|
| `cmd/server/main.go:557-558` | `r.Handle("/uploads/*", web.UploadsHandler(attachments.UploadDir))` hängt **vor** jeder Anmeldung (vor `/sso`, vor der geschützten Oberfläche), für **alle HTTP-Methoden**. |
| `internal/web/uploads.go:12-31` | `UploadsHandler`: `http.FileServer` über den ganzen Ordner. Kommentar wörtlich: „liefert den Ordner uploads unter /uploads/* ohne Anmeldung aus“. Gesperrt (404) nur: Ordnerlisten (`uploadsIsDir`, Z. 139-143) und private Ordner. |
| `internal/web/uploads.go:81` | Private Ordner: `esppdh`, `obligation`, `obligation_log`, `gauge_calibration`, `lab_order`, `stocktake` – sauber gegen Groß-/Kleinschreibung, Windows-Namen und Verweise geschützt (Z. 87-134). |
| `internal/web/uploads.go:42-75` | Fester Inhaltstyp je Endung, `nosniff`, CSP mit `sandbox` (außer PDF), `Content-Disposition: attachment` für Nicht-Bilder – **ohne Dateinamen** (Download heißt z. B. `1734567890123456789.docx`). **Kein `Cache-Control`.** |
| `internal/web/request_log.go:96` | `/uploads/` ist aus dem Anfrageprotokoll ausgenommen – Zugriffe tauchen heute nirgends auf. |
| `internal/web/security.go:318`, `internal/web/uuid_path.go:28` | `/uploads/` ist von CSRF-Prüfung und Pfad-Regel ausgenommen (nur GET sinnvoll). |

### 3.2 Wer Dateien unter `uploads` ablegt (Ordner je Verwendung)

| Ordner / Präfix (unter `uploads/`) | Schreiber (Datei:Zeile) | Zeile in einer Tabelle? | Angezeigt / genutzt |
|---|---|---|---|
| `<refType>/<refID>/<UnixNano>.<ext>` – allgemeine Anhänge: `ticket`, `fault`, `task`, `maintenance_task`, `setup`, `project`, `kvp`, `infrastructure`, `inventory`, `storage`, `business_partner`, `ms_document`, `purchase_order`, `maint_check_item`, `help` | `internal/modules/attachments/attachments.go:285-286, 324-326, 358-363`; Wege `POST /api/v1/attachments/{refType}/{refID}` (Z. 472-480, Arten-Liste `internal/web/api_guard.go:247-270`) | ja, `attachments` (`ref_type`, `ref_id`, `filepath`) | Bilderleiste/Anhänge (`web/static/ui/pdh-attachments.js:8`, `pdh-upload.js:39`), Datensatzbild (`internal/web/handler.go:2438-2452`), Dokumente-Baum der Anlage (`internal/web/infra_documents.go:349-354`) |
| `fault|ticket|task|maintenance_task/<id>/…` – Fotos aus Meldungen (Terminal, Leitstand, Easy-Modus) | `internal/web/record_photos.go:62-91` (Aufrufer `terminal_report.go:343, 452`, `easy_mode.go:422`, `GlobalPhotosWeb` Z. 96) | ja | wie oben |
| `maint_check_result/<Schritt>/…` – Fotos an Prüfpunkten | `internal/web/completion.go:1150` | ja (`ref_id` = Schritt, nicht Auftrag) | Fertigstellen-Assistent, Bilder über `internal/modules/maintenance/steps.go:1123-1135` |
| `maint_check_item/<Punkt>/…` – Bilder an Vorlagen-Punkten | über `/api/v1/attachments` (`api_guard.go:264`) | ja (`ref_id` = Checklistenpunkt) | Assistent, Plan-Editor |
| `maintenance_task|infrastructure/<id>/wartungsprotokoll-<Datum>-<8 Hex>.pdf` | `internal/web/protocol_generate.go:149-166` | ja (`doc_kind='protocol'`) | Knopf „Protokoll“ (`maintenance_web.go:499-514`, `maintenance_detail.gohtml:70`), Dokumente-Baum, **Text der Abschluss-Meldung** (`maintenance_protocol.go:126-127`) |
| `display/<zufällige uuid>/…` – Dokumente für Dashboard-Widget und Leitstand-Baustein „Dokumente“ | `internal/web/display_docs.go:134-140` | ja (`ref_type='display'`, ohne Besitzer-Datensatz) | `widgets/doc_view.gohtml:60-70` (img, PDF im iframe, Word/Excel per `fetch`), Leitstand `global_dashboard.go:285-286` |
| `inventory/<Teil>/bild-<16 Hex>.<ext>` – Teilebilder | `internal/web/part_images.go:274-293`, `part_scan_web.go:685-699` | ja (`ref_type='inventory'`), **zusätzlich als Text** `PDH_IMAGE_URL: /uploads/…` in `spare_parts.description` (`parts.go:27-44`) | Teileseite, **Betriebsmittelausgabe-Kiosk** (`bm_kiosk.go:353-354`, `bm.gohtml:308`) |
| `inventory/<Teil>/doc-<16 Hex>.pdf` – Datenblätter, Handbücher | `internal/web/part_documents.go:387-397` (Zeile Z. 373-377) | ja (`doc_kind`) | Teileseite |
| `inventory-scans/<Scan>/seite-…` – Lieferscheine, Rechnungen (KI-Erfassung) | `internal/web/part_scan.go:34, 345-346` | **nein**, nur in `inventory_scans` | `inventory_scan_detail.gohtml:36` (nur mit `canEditParts`) |
| `lab_order/…`, `stocktake/…`, `gauge_calibration/…`, `obligation/…`, `obligation_log/…`, `esppdh/…` | `lab_protocol.go:502-516`, `stocktake_docs.go:428-440`, `gauges_ops.go:206`, `infra_obligation_files.go:150, 368`, `esppdh_firmware.go:27` | ja (außer `esppdh`) | **schon heute privat**, nur über eigene geprüfte Wege (3.4) |
| `branding/<slot>-<16 Hex>.<ext>` – Logos | `internal/web/branding.go:28-30, 197-203` | nein, Adresse in `app_settings` (`branding.logo.*`) | Anmeldeseite (`login.gohtml:8, 83`), Kopf (`base.gohtml:9, 21, 49`, `frame.gohtml:8, 36`), Easy-Modus (`easy.gohtml:9, 130`), Mail Bestellbericht (`purchase_report_mail.gohtml:11`), App-Branding (`app_public_api.go:62`) |
| `signatures/<32 Hex>.<ext>` – Bilder der M365-Signaturen | `internal/web/m365_signature_image.go:60-75` | nein | **externe Mail-Empfänger** über `publicBaseURL + /uploads/signatures/…` |
| `avatars/<Benutzer-ID>-<JJJJMMTThhmmss>.jpg` – Profilbilder | `internal/web/avatar.go:33, 235-240` | nein, Name in `users.avatar_path` | über eigenen Weg `/avatar/{id}` (nur angemeldet, `avatar.go:87-111`) – **aber zusätzlich** unter `/uploads/avatars/…` erreichbar, Name aus Benutzer-ID und Sekunde erratbar |
| `office-templates/<Zufall>.<ext>` – Office-Vorlagen | `internal/web/m365_templates.go:29, 215` | nein, in `office_templates` | über eigenen Weg `/m365/templates/{id}/download` (`m365_templates.go:315-330`) – **zusätzlich** unter `/uploads/office-templates/…` |

Außerhalb von `uploads` und damit nicht betroffen: Chat-Dateien (`chat_files`, `chat.go:23`, Auslieferung
`chat_actions.go:320`), Folienbilder des Infobildschirms und Bildschirmschoners (in der Datenbank, Wege
`terminal_global.go:485-498`, `screensaver.go:738-741`), Sicherungen.

### 3.3 Wo `/uploads/…`-Adressen dauerhaft gespeichert oder weitergegeben werden

- `attachments.filepath` (relativ, teils mit `\` unter Windows – `steps.go:1135` und `maintenance_web.go:514`
  ersetzen sie; **Inventur-Dateien mit Präfix `uploads/`** – `stocktake_docs.go:432, 440`).
- `spare_parts.description` mit `PDH_IMAGE_URL: /uploads/…` (`parts.go:27-44`, `part_scan_web.go:699`).
- `app_settings` `branding.logo.*` (`branding.go:201-203`).
- **Chat-Verlauf und Mail** der Wartungs-Abschlussmeldung: „Protokoll: /uploads/…“ (`maintenance_protocol.go:78,
  126-127`, verschickt über `mailSystemNotify`, `user_mail.go:48`; im Mailtext nur als Text, kein Link, weil die
  Zeile nicht mit „/“ beginnt – `user_mail.go:35`).
- Bereits verschickte M365-Signaturen (in Exchange gespeichert, absolute Adresse).
- Kopien außerhalb des PDH: Nextcloud-Spiegel der Anhänge (`attachments.go:563`), Netzlaufwerk
  (`drives.go:571`), Sicherungen (`backup.go:64`) – eigene Zugriffsregeln, nicht Teil dieses Pakets.

### 3.4 Was schon richtig geschützt ist (Vorbilder für den Bau)

| Weg | Muster |
|---|---|
| `infra_obligation_files.go:250-303` | Recht am Eintrag, Zeile aus `attachments`, Pfad nur im gesperrten Ordner, `Content-Disposition` mit Namen, `nosniff`, `CSP sandbox`, `Cache-Control: private, no-store`, `http.ServeContent` (HEAD und Range inklusive). |
| `gauges_ops.go:388`, `lab_orders.go:661`, `stocktake_docs.go:694` | dasselbe Muster für Kalibrierscheine, Laborprotokolle, Inventurunterlagen. |
| `avatar.go:87-111` | eigener Weg nur angemeldet, `Cache-Control: private`. |
| `screensaver.go:738-765` | Ausweis statt Cookie, Freigabe bei jedem Abruf geprüft. |
| `record_photos.go:35-47` | **HMAC-Kurzzeit-Schlüssel** (`photoTokenSig`, `checkPhotoToken`) – Vorbild für Variante B. |

### 3.5 Verbraucher, die heute ohne Browser-Anmeldung auf `/uploads` zugreifen

| Verbraucher | Was | Anmeldung heute | Folge bei „nur mit Anmeldung“ |
|---|---|---|---|
| **Anmeldeseite, Easy-Modus** (`/e/…`, öffentlich laut `handler.go:3583`) | Logo | keine | muss öffentlich bleiben → Klasse „öffentlich“ |
| **Externe Mail-Empfänger** | Signaturbilder, Logo im Bestellbericht | keine | öffentlich bleiben |
| **PDH-App** | nur das Logo über `/api/app/v1/branding` (`app_public_api.go:62`); Vorgänge in der App liefern **keine** Dateiadressen (`app_work*.go` ohne Anhänge) | Gerätetoken (nicht für `/uploads`) | heute keine Wirkung; spätere Fotos in der App brauchen einen eigenen Weg (Abschnitt 5, Variante B) |
| **Anlagenterminal, BM-Kiosk** | Teilebilder (`bm.gohtml:308`), Fotos und Prüfpunkt-Bilder im Fertigstellen-Assistenten (`completion_wizard.gohtml:694`) | Cookie `pdh_token` des Systembenutzers bzw. der Karte (`handler.go:3446-3471`) | Cookie wird mitgeschickt → funktioniert, **wenn der Terminal-Benutzer bzw. die Karte den Datensatz sehen darf**. Im Browser zu prüfen. |
| **Leitstand für Gäste** (`board_public`, `board_public_outside`, Paket 0.82.264) | Baustein „Dokumente“ (`global_dashboard.go:285-286`, `doc_view.gohtml`) | keine | bricht ohne eigenen Weg → Klasse „Leitstand-Dokument“ |
| **Infobildschirm, Bildschirmschoner** | Folienbilder | eigene Wege, nicht `/uploads` | keine Wirkung |
| **Web-Push** | Symbole `/icon-192.png`, `/favicon-32.png` (`sw.js:31-32`) | – | keine Wirkung |
| **Schnittstellen-Programme** (REST mit Bearer-Token) | Adressen aus `GET /api/v1/attachments/…` | Bearer statt Cookie | muss **Bearer** akzeptieren (wie `middleware.Auth`) |
| **Nextcloud-Theming** | Logo als Datei (`nextcloud_theming.go:34`, `LogoFile`) | lokal | keine Wirkung |
| **Grafana** | keine Verweise auf `/uploads` gefunden | – | keine Wirkung |
| **Cloudflare-Tunnel / Proxy** | heute **ohne** `Cache-Control` – Cloudflare speichert Bilder und PDF nach Endung standardmäßig im Rand-Zwischenspeicher | – | wichtig: ab Teil 1 `Cache-Control: private` senden; nach dem Durchsetzen den Cloudflare-Zwischenspeicher einmal leeren (Anwender, sofern dort Regeln greifen) |

### 3.6 Lesen ohne HTTP – nicht betroffen

PDF- und Export-Erzeugung lesen Dateien **direkt von der Platte**, nicht über `/uploads`:
`maintenance_protocol.go:236-242, 269` (`uploadPath`), `protocol_build.go:177`, `internal/modules/protocol/render.go:296-304`,
`export_preview.go:463`, Logos über `exportLogoFile()` (`branding.go:121`), KI-Erfassung `part_scan_web.go:658`,
Sicherung, Spiegelung (`internal/ha/mirror.go:123`), Netzlaufwerk, Nextcloud-Kopie. Daran ändert dieser Entwurf
nichts.

### 3.7 Weitere Befunde

1. **Kein Index auf `attachments.filepath`** (nur `idx_attach_ref`, Migration 008). Die Prüfung „Pfad → Zeile“
   braucht einen (Migration).
2. **`GET /api/v1/attachments/{art}/{id}`** prüft keine Sicht auf den Datensatz (`api_guard.go:277-285`, nur
   private Arten → 404; Bestand, AGENTS.md Punkt 45/52). Wer eine Kennung kennt, bekommt die Liste samt Adressen.
   Gehört logisch zu diesem Paket (Frage 13).
3. Die Anlagen-Detailseite prüft die Abteilung der Anlage nicht (`infra_web.go:550 ff.`, Bestand Punkt 52). Für
   Dateien an Anlagen schlägt der Entwurf die **strengere** Regel vor (Abteilung und Bau-Sperre, Frage 5).
4. Dateinamen: allgemeine Anhänge `UnixNano` (nicht erratbar), Protokolle Datum + 8 Hex-Zeichen (schwer
   erratbar), **Profilbilder Benutzer-ID + Sekunde (erratbar)**. Das Hauptrisiko ist aber nicht das Raten, sondern
   **weitergegebene oder einmal gesehene Adressen**.
5. Prüfpunkt-Fotos hängen am Schritt, Vorlagen-Bilder am Checklistenpunkt – für die Sicht muss der Besitzer über
   eine Verknüpfung ermittelt werden (Schritt → Auftrag; Punkt → Plan bzw. „jeder mit Wartungssicht“).

## 4. Einteilung der Dateien in Klassen

| Klasse | Ordner / Erkennung | Beispiele |
|---|---|---|
| **K1 öffentlich** | `branding/`, `signatures/` | Logos, Signaturbilder |
| **K2 am Datensatz** | Zeile in `attachments` mit bekanntem `ref_type` | Anhänge und Fotos an Vorgängen, Anlagen, Teilen, Lagerorten, Partnern, Bestellungen, MS-Dokumenten, Projekten, KVP; Wartungsprotokolle; Prüfpunkt-Bilder |
| **K3 für alle Angemeldeten** | `ref_type` `help`, `display` | Handbuch-Bildschirmfotos, Dashboard-/Leitstand-Dokumente |
| **K4 nur über eigenen Weg** (unter `/uploads` immer 404) | heutige private Ordner + `avatars/`, `office-templates/`, `inventory-scans/` (letzterer: Weg wird ergänzt) | Firmware, Prüfnachweise, Kalibrierscheine, Labor, Inventur, Profilbilder, Office-Vorlagen, Lieferschein-Scans |
| **K5 verwaist** | keine Zeile, unbekannter Ordner, `ref_type` ohne Regel, Datensatz gelöscht | Reste alter Versionen, abgebrochene Uploads |

Die Klasse wird **nur aus der Datenbankzeile und dem ersten Ordnernamen** bestimmt (bereinigter Pfad, gleiche
Regeln wie `uploadsHidden`), nie aus der Endung.

## 5. Lösungsvarianten

### Variante A – Adresse bleibt, Anmeldung und Sicht je Datei

`/uploads/<pfad>` bleibt; der Weg bestimmt die Klasse (Abschnitt 4), verlangt für K2/K3/K5 eine gültige Sitzung
(Cookie oder Bearer) und prüft für K2 die Sicht auf den Besitzer-Datensatz mit **den vorhandenen Funktionen**.

- **Vorteile:** alle gespeicherten Adressen (Beschreibungen, Einstellungen, Chat, Mail, Lesezeichen) bleiben
  gültig; `<img>` und PDF-`<iframe>` am selben Ursprung schicken das Cookie selbst mit; keine Datenmigration; ein
  Ort für die Regel; Rückfallschalter einfach.
- **Nachteile:** je Abruf eine Prüfung (Datenbank) – bei Listen mit vielen Bildern spürbar, daher Zwischenspeicher
  nötig; Verbraucher ohne Cookie (Leitstand-Gäste) brauchen eine Sonderlösung; der Weg muss alle Sitzungsarten des
  PDH kennen (Terminal, Kurzsitzung, Leitstand-Besuch, Bearer).

### Variante B – kurzlebige signierte Adressen

Beim Erzeugen einer Seite oder Antwort erhält jede Datei eine Adresse mit HMAC-Signatur (Datei, Person bzw. Gerät,
Ablauf wenige Minuten) – Vorbild `record_photos.go:35-47`.

- **Vorteile:** keine Datenbankprüfung beim Abruf (nur Signatur und Ablauf); funktioniert für Verbraucher ohne
  Cookie (App, Gäste, fremde Programme); ein weitergegebener Link verfällt von selbst.
- **Nachteile:** **alle** Stellen, die heute `/uploads/…` ausgeben (rund 15, Abschnitt 3.2/3.3), müssten umgebaut
  werden; gespeicherte Adressen (Beschreibung, Chat, Mail) gehen kaputt; Browser-Zwischenspeicher greift kaum
  (Adresse ändert sich); Rechteentzug wirkt erst nach Ablauf; Signaturschlüssel muss auf beiden Servern gleich
  sein; „an die Person gebunden“ braucht ohnehin das Cookie.

### Variante C – Dateien aus dem web-zugänglichen Ordner nehmen

Dateien nach `files/` (außerhalb `uploads`) verschieben und nur über geprüfte Wege je Fachseite ausliefern (wie
heute Chat, Prüfnachweise).

- **Vorteile:** kein allgemeiner Dateiserver mehr; ein Fehler in der Klassenregel kann nichts preisgeben.
- **Nachteile:** Umzug von Tausenden Dateien auf beiden Servern und 202, `attachments.filepath` umschreiben,
  Sicherung/Wiederherstellung, Spiegel-rsync, Nextcloud- und Laufwerkskopien, `sync_purge.go:434-441`,
  `uploadPath` anpassen; alle Adressen ändern sich; hohes Betriebsrisiko für wenig Zusatznutzen gegenüber A.

### Empfehlung: A als Grundlage, B nur gezielt, C nicht

- **A** für alle Dateien.
- **Kein B jetzt.** Für Leitstand-Gäste reicht ein **geprüfter Weg mit Live-Prüfung** (Datei steht in einem
  Baustein eines für Gäste sichtbaren Leitstands, Abschnitt 6.6) – das ist einfacher als Signaturen und wirkt
  sofort, wenn der Baustein geändert wird. B wird erst gebaut, wenn die PDH-App Dateien anzeigen soll (dort als
  `/api/app/v1/files/{id}` mit App-Signatur oder als kurzlebige Adresse).
- **Kein C.** Nur die schon bestehenden privaten Ordner bleiben, wie sie sind; Profilbilder, Office-Vorlagen und
  Scans werden unter `/uploads` gesperrt (sie haben eigene Wege bzw. bekommen einen).

## 6. Technische Einzelheiten der Empfehlung

### 6.1 Ablauf je Abruf

1. Nur `GET` und `HEAD`, sonst 405.
2. Pfad bereinigen wie heute (`uploadsHidden`, `uploadsInPrivate`, `uploadsIsDir` bleiben unverändert davor).
3. Klasse bestimmen: K1 über den ersten Ordner; sonst Zeile in `attachments` über den normalisierten Pfad
   (`/` statt `\`, ohne führendes `uploads/`), ein Treffer → K2/K3; mehrere Treffer (Kopien teilen Dateien,
   `sync_purge.go:434`) → sichtbar, wenn **eine** Zeile sichtbar ist; kein Treffer → K4 (bekannter Ordner) oder K5.
4. K1: ausliefern. K4: 404.
5. Sonst Person ermitteln **wie die Oberfläche** (`sessionToken`/`sessionUser` samt Rückzug, Terminal-Sitzung,
   Kurzsitzung, `users.tokens_valid_after`) oder per Bearer (wie `middleware.Auth`, mit `api_guard.go:432-444`).
6. K2: Sicht prüfen (Tabelle Abschnitt 7). K3: angemeldet genügt. K5: nur Administratoren.
7. Antwort: wie heute über `http.ServeContent` (HEAD, Range, `If-Modified-Since` → 304).

### 6.2 Antworten

| Fall | „nur melden“ | „durchsetzen“ |
|---|---|---|
| nicht angemeldet, Seitenaufruf (`Sec-Fetch-Dest: document` bzw. `Accept: text/html`) | ausliefern, zählen | Weiterleitung zur Anmeldung; danach zurück zur Datei, falls die Anmeldung einen Rücksprung kennt (beim Bau prüfen) |
| nicht angemeldet, eingebettet (`<img>`, `fetch`) | ausliefern, zählen | 401 ohne Inhalt |
| angemeldet, keine Sicht / verwaist ohne Admin / unbekannt | ausliefern, zählen | **404** (verrät nicht, ob es die Datei gibt) |
| Datenbank nicht erreichbar | ausliefern, zählen „nicht prüfbar“ | 503 (im Zweifel verweigern) |

### 6.3 Kopfzeilen

- `Cache-Control: private, no-cache` für K2/K3/K5 (der Browser fragt jedes Mal kurz nach – Antwort meist 304 ohne
  Inhalt –, damit Rechteentzug sofort wirkt; `private` verhindert Speichern bei Cloudflare und Proxys).
  K1: `public, max-age=3600`.
- `Content-Disposition` mit dem **ursprünglichen Dateinamen** aus `attachments.filename` (`inline` für Bilder und
  PDF, sonst `attachment`) – Nebennutzen: Downloads heißen wieder wie hochgeladen.
- `nosniff`, fester Typ und CSP wie heute (`uploads.go:42-75`). PDF ohne `sandbox`, damit der Betrachter im
  `<iframe>` funktioniert (unverändert).

### 6.4 Leistung

- Index auf `attachments` für den normalisierten Pfad (Migration).
- Zwischenspeicher **je Server** für das Ergebnis der Sichtprüfung: Schlüssel (Person, Sitzungsbeginn,
  `ref_type`, `ref_id`), 60 s, höchstens 20 000 Einträge, geleert bei Rechteänderung (vorhandener
  Rechte-Zwischenspeicher) und beim Abmelden. Eine Liste mit 200 Bildern desselben Datensatzes kostet damit eine
  Prüfung, nicht 200.
- Messziel: Seite mit 200 Teilebildern lädt am Testverbund höchstens 20 % langsamer als heute (Messung mit
  `deploy/lab/seitenaufbau/messung.js`, vorher/nachher).

### 6.5 Verbund und Spiegel

Beide Server liefern aus (Dateien per rsync gespiegelt, Sitzungen gemeinsam in der Datenbank). Der Rückzug einer
Sitzung gilt an beiden Servern (30-s-Zwischenspeicher wie heute, `session_revoke.go`). Der Zähler (6.7) schreibt
am aktiven Server in die Datenbank; am Spiegel (nur lesen) zählt er nur im Speicher und im Server-Protokoll.

### 6.6 Leitstand-Gäste

Neuer Weg `GET /global/{Leitstand}/doc/{Datei-ID}`: liefert die Datei nur, wenn (a) die Datei `ref_type='display'`
hat, (b) sie in einem Baustein „Dokumente“ dieses Leitstands steht und (c) der Leitstand für diesen Gast sichtbar
ist (dieselbe Regel wie die Leitstandseite seit 0.82.264, innen/außen). `docViewFor` gibt für Gäste diese
Adresse aus, für Angemeldete weiter `/uploads/…`. Keine Signatur, Prüfung bei jedem Abruf.

### 6.7 Schalter und Zähler (Verwaltung → Server → Security)

- Einstellung `security.uploads_mode` = `report` („nur melden“, Vorgabe ab Teil 1) | `enforce` („durchsetzen“) |
  `off` (Notbremse: wie heute, ohne Zählen). Recht `system.security` (vorhanden, nur überall). Muster wie
  `security.csp_mode` (`security.go:27`, `security_page.go:161-166`).
- Zähler je Tag, Klasse und Grund (ohne Anmeldung / ohne Sicht / verwaist / nicht prüfbar) in einer Tabelle wie
  `security_csp_reports`, 30 Tage aufbewahrt, **ohne Personen- und Dateinamen**; dazu die häufigsten `ref_type`.
  Im Server-Protokoll je Fall eine Zeile auf Stufe „Info“ (Pfad, Person, Grund) zum Nachforschen, mit Drossel.
- Anzeige auf der Security-Seite: „Dateien (/uploads): in 7 Tagen X Abrufe ohne Anmeldung, Y ohne Sicht, Z
  verwaist – würden beim Durchsetzen abgewiesen“.

### 6.8 Bestehende Dateinamen

**Kein Umbenennen nötig.** Alle Klassen ergeben sich aus Zeile bzw. Ordner. Einmalig beim Bau prüfen (nur lesend,
am Testverbund und vor dem Einspielen auf 202): Zahl der Dateien unter `uploads` ohne passende Zeile je Ordner
(Kandidaten für K5) – Befehl kommt mit dem Bauplan.

## 7. Rechte- und Sichtregeln je Klasse

Grundsatz: **Wer die Detailseite (bzw. den Reiter, der die Datei zeigt) sehen darf, darf die Datei sehen.** Es
werden nur vorhandene Funktionen aufgerufen.

| Klasse / `ref_type` | Wer darf die Datei sehen | Vorhandene Prüfung |
|---|---|---|
| K1 `branding/`, `signatures/` | jeder, auch ohne Anmeldung | – |
| `ticket`, `fault`, `task`, `maintenance_task`, `setup` | wer den Vorgang sieht: Abteilung, Ansichtsrecht der Art, Bau-Sperre, Archiv bleibt lesbar | `requestScope` + `recordInScope` (`dept_scope.go:331, 452`), `canViewRec` (`view_rights.go:240`), `workKindViewOK` (`work_brief.go:88`) – wie `WorkBrief` (`work_brief.go:62-70`) |
| `maint_check_result` (Schritt), `maint_check_item` (Punkt) | wie der Wartungsauftrag des Schritts; Vorlagen-Bilder: wer Wartung sehen darf | Schritt → Auftrag, dann wie oben; Punkt: `maintenance.view` irgendwo |
| `project`, `kvp` | `projects.view`/`kvp.view` bzw. Mitglied/Einreicher, Abteilung | `canViewRec` mit `viewRights` |
| `infrastructure` | `infrastructure.view` **in der Abteilung der Anlage**, Bau-Sperre (strenger als die heutige Detailseite, Frage 5) | `canViewInfra`, `recordInScope`, `recordLocked` (`perm_gate.go:413`) |
| `inventory` | Teilebild und Datenblatt/Handbuch: jede angemeldete Person (Frage 3); andere Anhänge am Teil: Lagersicht | `canSeePart` (`stock_scope.go:63`) |
| `storage` | Lagersicht am Ort | `canSeeStorage` |
| `business_partner` | `canViewPartners` (`partners.go:29`) | – |
| `purchase_order` | `procurement.view` in der Abteilung der Bestellung | `hasPermRec(…, permPurchaseView, …)` |
| `ms_document` | `canMSView` (`ms.go:66`) | – |
| K3 `help`, `display` | jede angemeldete Person; Gäste nur über 6.6 | – |
| K4 | niemand über `/uploads` | bisherige eigene Wege |
| K5 verwaist | nur Rolle Administrator (Frage 6) | `actorIsAdmin` |

**Kein neues Recht.** Der Schalter nutzt `system.security`; alle Sichtregeln bestehen schon.

### Auswirkung auf die einzelnen Verbraucher (nach dem Durchsetzen)

- **Angemeldete im Browser:** keine Änderung, solange sie den Datensatz sehen. Fremde Abteilung / Anlage im Bau:
  Bild bleibt leer bzw. „nicht gefunden“ – das ist gewollt.
- **Anlagenterminal und BM-Kiosk:** funktionieren mit dem Terminal-Benutzer bzw. der Karte. Teilebilder im Kiosk
  gehen bei Frage 3 = Ja immer. Fotos im Fertigstellen-Assistenten: nur, wenn Terminal-Rolle bzw. Karte den Auftrag
  sieht (im Browser prüfen; sonst Recht der Rolle anpassen, niemand soll ausgesperrt werden).
- **Leitstand-Gäste:** Baustein „Dokumente“ über 6.6; alles andere sehen Gäste ohnehin nicht.
- **PDH-App:** keine Wirkung (zeigt keine Dateien); das Logo bleibt öffentlich.
- **E-Mail:** Logo und Signaturbilder bleiben öffentlich. Die Abschlussmeldung der Wartung nennt künftig den
  **Wartungsauftrag** (Seite mit Knopf „Protokoll“) statt des Dateipfads (Frage 14); alte Meldungen mit Pfad
  funktionieren nach Anmeldung.
- **Fremde Programme über die Schnittstelle:** mit Bearer-Token wie bisher; ohne Token nicht mehr.
- **PDF-, Excel-Erzeugung, Sicherung, Spiegel, Nextcloud-Kopie:** keine Wirkung (lesen von der Platte).

## 8. Teilpakete

| Teil | Inhalt | Nutzen | Aufwand | Risiko für den Betrieb |
|---|---|---|---|---|
| **1 – Messen** (0.82.279, Migration 421) | Klassenbestimmung, Zähler und Anzeige auf der Security-Seite, Schalter mit Vorgabe „nur melden“; Index für `filepath`; `Cache-Control: private`; `Content-Disposition` mit Dateinamen; nur `GET`/`HEAD`; `avatars/`, `office-templates/` unter `/uploads` sperren (Frage 7) | sofort sichtbar, wer heute ohne Anmeldung zugreift; Cloudflare speichert nichts mehr zwischen | mittel | gering – Auslieferung bleibt, nur Kopfzeilen und zwei Ordner |
| **2 – Sichtprüfung** (0.82.280) | Regeln aus Abschnitt 7 inkl. Schritt/Punkt-Zuordnung, Zwischenspeicher; im Modus „nur melden“ zählt sie „ohne Sicht“; Bearer-Unterstützung; `GET /api/v1/attachments/{art}/{id}` mit derselben Sicht (Frage 13); eigener Weg für Lieferschein-Scans | Regeln fertig und messbar, bevor etwas gesperrt wird | groß | gering (noch „nur melden“) |
| **3 – Verbraucher anbinden** (0.82.281) | Leitstand-Weg 6.6; Abschlussmeldung mit Auftragslink; Prüfung Terminal/BM-Kiosk/Karte; Handbuch | nichts bricht beim Durchsetzen | mittel | gering |
| **4 – Durchsetzen** (0.82.282) | Vorgabe `enforce` (für alle Server), nach mindestens 14 Tagen Messung am Testverbund und Blick auf die Zähler von 202 (Frage 9); Rückfallschalter bleibt; Änderungsprotokoll unter „Sicherheit“ | Ziel erreicht | klein | mittel – wer etwas übersehen hat, sieht leere Bilder; Notbremse „nur melden“ |

Je Teil: `go vet ./...`, `go test ./...` samt Integrationstests, Codex-Prüfung, Handbuch (Kapitel „Administration“
→ Security, „Versionen & Updates“) und `CHANGELOG.md` nachziehen.

**Tests (Auswahl):** je `ref_type` ein Fall „sieht“/„sieht nicht“ (Abteilung, Bau-Sperre, ohne Ansichtsrecht,
archiviert lesbar); abgemeldetes und zurückgezogenes Token (`tokens_valid_after`); Bearer; Terminal-Sitzung und
Kurzsitzung am Leitstand; Kopien mit mehreren Zeilen; Windows-Schreibweisen und Pfadtricks (bestehende Tests von
`uploads.go` weiter grün); HEAD und Range; 304; Modus `report`/`enforce`/`off`; Zähler am Spiegel; Leitstand-Gast
mit Datei in einem/keinem Baustein; Wächter „jeder `ref_type`, der in `attachments` geschrieben wird, hat eine Regel
in der Tabelle“ (neue Arten fallen sonst als verwaist nur Administratoren zu – sicher, aber sichtbar im Test).

**Browserprüfung (Teil 3 und 4):** Störung mit Fotos, Wartungsauftrag mit Protokoll-PDF (im neuen Fenster und im
Lesebereich), Prüfpunkt-Fotos im Assistenten, Teileseite mit Bild und Datenblatt, BM-Kiosk, Anlagen-Dokumente-Baum,
Dashboard-Widget und Leitstand-Baustein „Dokumente“ (Bild, PDF, Word, Excel) als Angemeldeter und als Gast, Terminal
mit Karte; Konto ohne Sicht → Bild fehlt, Adresse direkt → Anmeldung bzw. 404; beide Rahmen, Fiori/Fluent,
hell/dunkel, 390/1366 px; Security-Seite mit Zählern.

## 9. Entscheidungsfragen an den Anwender

Antwort je Frage mit „Ja“, „Nein“ oder „Passt“ (= Empfehlung übernehmen).

1. **Grundsatz:** Dateien unter `/uploads` nur noch mit Anmeldung und nur für Personen, die den zugehörigen
   Datensatz sehen dürfen; die Adressen bleiben gleich (Variante A). *Empfehlung: Ja.*
2. **Öffentlich bleiben nur** Firmenlogos und M365-Signaturbilder. *Empfehlung: Ja.*
3. **Teilebilder, Datenblätter und Handbücher der Ersatzteile** darf jede angemeldete Person sehen (auch
   Terminal und Betriebsmittelausgabe); andere Anhänge am Teil nur mit Lagersicht. *Empfehlung: Ja.*
4. **Dokumente für Dashboard und Leitstand:** jede angemeldete Person; Gäste am Leitstand nur die Dateien, die in
   einem Baustein dieses Leitstands stehen. *Empfehlung: Ja.*
5. **Anhänge an Anlagen** nur mit Ansichtsrecht in der Abteilung der Anlage und unter Beachtung der Bau-Sperre –
   strenger als die heutige Anlagenseite (deren Lücke bleibt ein eigener Punkt). *Empfehlung: Ja.*
6. **Verwaiste Dateien** (kein Datensatz mehr, unbekannter Ordner) sehen nur Administratoren. *Empfehlung: Ja.*
7. **Profilbilder und Office-Vorlagen** sind schon mit Teil 1 unter `/uploads` gesperrt (sie haben eigene,
   geprüfte Wege). *Empfehlung: Ja.*
8. **Einführung in zwei Stufen:** Teil 1–3 „nur melden“ (nichts wird gesperrt, nur gezählt), Teil 4 schaltet für
   alle Server auf „durchsetzen“; der Schalter unter Security bleibt als Notbremse. *Empfehlung: Passt.*
9. **Messzeit:** mindestens 14 Tage „nur melden“ am Testverbund, und vor dem Durchsetzen auf 202 die Zähler dort
   ansehen (du). *Empfehlung: Ja.*
10. **Signierte Kurzzeit-Adressen** (Variante B) jetzt nicht bauen – erst, wenn die App Fotos zeigen soll.
    *Empfehlung: Ja.*
11. **Kein Umzug der Dateien** in einen anderen Ordner (Variante C). *Empfehlung: Ja.*
12. **Alte Adressen** in Mails, Chat und Lesezeichen bleiben gültig, aber nur noch nach Anmeldung – keine
    zusätzliche Übergangsfrist mit freiem Zugriff außer der Messzeit. *Empfehlung: Ja.*
13. Die Liste der Anhänge über die Schnittstelle (`/api/v1/attachments/{art}/{id}`) bekommt **im selben Paket**
    dieselbe Sichtprüfung. *Empfehlung: Ja.*
14. Die Mitteilung „Wartung abgeschlossen“ nennt künftig den **Wartungsauftrag** (mit Knopf „Protokoll“) statt des
    Dateipfads. *Empfehlung: Ja.*
15. **Einordnung:** eigenes Paket „Sicherheitspaket 7 – Anhänge nur mit Anmeldung“ (nicht in Paket 6 mit den
    übrigen Audit-Punkten). *Empfehlung: Ja.*

## 10. Risiken

- **Übersehener Verbraucher** (z. B. ein Wandbildschirm ohne Anmeldung mit eingebettetem Bild, ein Fremdprogramm
  ohne Token): wird durch die Messzeit sichtbar; Notbremse „nur melden“.
- **Terminal-Rollen ohne Sicht** auf Vorgänge ihrer Anlage: Fotos im Assistenten fehlen. Gegenmittel: Prüfung in
  Teil 3, ggf. Rechte der Rolle per Migration ergänzen (niemand wird ausgesperrt).
- **Leistung** bei Bilderlisten: Zwischenspeicher und Index; Messung vor/nach.
- **Cloudflare-Zwischenspeicher** könnte bis zum Ablauf alte, öffentlich gespeicherte Kopien ausliefern → nach
  Teil 1 einmal leeren (Anwender, nur falls im Cloudflare-Konto Speicherregeln greifen).
- **Fehler in der Klassenregel** könnte Dateien zu großzügig freigeben – daher: unbekannt = verwaist = nur
  Administratoren; Wächter-Test für alle `ref_type`.
- **Spiegel/Verbund:** kurz nach dem Hochladen fehlt eine Datei am Spiegel (rsync) – wie heute, keine neue Wirkung.
- **Anmelde-Rücksprung:** führt die Anmeldung nicht zurück zur Datei, landet die Person auf der Startseite – lästig,
  aber nicht gefährlich (beim Bau prüfen).

## 11. Bewusst nicht enthalten

- Umzug der Dateien (Variante C) und signierte Adressen (Variante B) – siehe Fragen 10 und 11.
- Kopien außerhalb des PDH: Nextcloud-Spiegel und Deck, Netzlaufwerke, Sicherungsdateien, Exchange-Signaturen –
  dort gelten deren eigene Freigaben.
- Die Lücke der Anlagen-Detailseite ohne Abteilungsprüfung (Bestand) und weitere offene Audit-Punkte
  (Sicherheitspaket 6).
- Virenprüfung oder Bereinigung hochgeladener Dateien, Verschlüsselung der Dateien auf der Platte.
- Datei-Freigabelinks für Externe („Link teilen“) – wäre ein eigener Wunsch.
- Änderungen an Chat-Dateien, Folienbildern, Bildschirmschoner (schon geschützt, außerhalb von `uploads`).
