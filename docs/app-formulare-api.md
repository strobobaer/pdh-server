# Schnittstelle: Ausfüllformulare in der PDH-App (ab Server 0.82.432)

Für die App-Entwicklung. Quelle im Server: `internal/web/app_forms.go`.

## 1. Grundlagen

- Basis: `/api/app/v1/forms`. Anmeldung wie bei allen App-Wegen: `Authorization: PDHApp <token>`, `X-PDH-Ts`,
  `X-PDH-Nonce`, `X-PDH-Sig` (Signatur über Methode, Pfad samt Query, Zeit, Nonce und Körper),
  `X-PDH-App-Version`.
- Jeder schreibende Aufruf braucht `X-PDH-Once` (UUID). **Für jeden neuen Inhalt eine neue Once.** Nur die
  unveränderte Wiederholung desselben Aufrufs nimmt dieselbe (`X-PDH-Once-Replay: 1`): Der Server prüft, ob der erste
  Versuch wirklich angekommen ist, und holt ihn sonst nach. Doppelt wirkt nichts.
- Kennungen (`{id}` eines Entwurfs, `{fileID}` einer Datei) vergibt das Gerät: UUID, **klein geschrieben**. Sie
  gelten nur für die angemeldete Person bzw. den Entwurf. Fremdes und Unbekanntes antworten gleich (404).
- Ob die Person Formulare ausfüllen darf, steht in `GET /api/app/v1/me` unter `perms["app.forms"]`.
- Ein Server vor 0.82.432 kennt die Wege nicht (404 ohne `code`).

Nötige Rechte: `app.use`, `app.forms` („Formulare in der App ausfüllen“) und `forms.view`, jeweils an der Abteilung
des Formulars. Dazu das Sichtrecht am Bezug.

## 2. Vorlagen laden: `GET /api/app/v1/forms`

```json
{
  "server_time": "2026-12-26T10:00:00+01:00",
  "limits": {"max_photos": 10, "max_photo_bytes": 20971520, "max_form_photo_bytes": 62914560,
             "max_sign_bytes": 307200, "max_text": 10000},
  "forms": [
    {"id": "0199…", "number": "FB-0012", "name": "Übergabe", "revision": 3, "base_revision": 2,
     "fingerprint": "…", "department": "Fertigung",
     "refs": {"asset": "allowed", "gauge": "none", "person": "none", "storage": "none", "record": "none"},
     "fields": [
       {"type": "in.text", "key": "name", "label": "Name", "required": true},
       {"type": "in.number", "key": "menge", "label": "Menge", "unit": "kg", "min": 0, "max": 100},
       {"type": "in.choice", "key": "ok", "label": "In Ordnung?", "options": ["Ja", "Nein"], "required": true},
       {"type": "in.text", "key": "grund", "label": "Grund", "required": true,
        "show_if": {"key": "ok", "op": "eq", "value": "Nein"}},
       {"type": "in.photo", "key": "foto", "label": "Foto", "max_photos": 2},
       {"type": "in.sign", "key": "unterschrift", "label": "Unterschrift", "required": true}
     ]}
  ],
  "ref_options": {"asset": [{"id": "0199…", "label": "Halle 1 › Presse 3"}]}
}
```

- Feldarten: `in.text`, `in.number`, `in.date`, `in.choice`, `in.check`, `in.photo`, `in.sign`, `in.ref` (mit `ref`:
  `asset`, `gauge`, `part`, `person`, `storage`).
- `refs`: Bezug des ganzen Formulars, `none`, `allowed` oder `required`. `record` (Ticket, Störung, Aufgabe,
  Wartungsauftrag) hat keine Auswahlliste; die App schickt ihn nur aus dem geöffneten Vorgang heraus.
- `ref_options` ist für den Offline-Speicher. `gauge`, `storage`, `part` enthalten höchstens 100, `person` höchstens
  300 Einträge. Der Server prüft jede Auswahl beim Senden erneut.
- `revision` und `base_revision` mit dem Entwurf speichern und beim Anlegen mitschicken. So bleibt ein offline
  begonnener Entwurf auf dem geladenen Stand.
- **Ein neuer Entwurf geht nur mit der heute gültigen Fassung oder einer, die in den letzten 30 Tagen noch galt**
  (auch die der Firmenvorlage). Sonst `409 app_form_outdated`: Vorlagen neu laden, die Antworten am Gerät behalten und
  in die neue Fassung übernehmen. Einmal angelegte Entwürfe lassen sich immer abgeben. Die Vorlagen deshalb bei jeder
  Verbindung auffrischen und offene Entwürfe zuerst anlegen.

## 3. Ablauf

1. `PUT /forms/instances/{id}` (Antworten, `version: 0`)
2. Fotos: `PUT …/files/{fileID}`, eines nach dem anderen
3. Unterschrift: `PUT …/files/{fileID}` **zuletzt**
4. `POST …/submit`

Jede Antwort mit Stand liefert `version`; der nächste Aufruf schickt genau diese. Ändern sich Antworten oder Fotos
nach der Unterschrift, entfernt der Server die Unterschrift (`sign_reset` nennt die Felder) – dann neu zeichnen
lassen und mit neuer `fileID` senden. Meldet Schritt 1 `problems`, erst berichtigen und dann unterschreiben lassen.

**Die Unterschrift trägt den gesehenen Inhalt** (Abschnitt 6). Beim Unterschreiben speichert die App die angezeigten
Antworten und Fotos zusammen mit dem Bild und sendet später genau diese – nie den Stand aus einer Serverantwort.

## 4. Stand (Antwortform)

```json
{
  "instance_id": "0199…", "client_id": "6f1c…", "document_id": "0199…", "revision": 3,
  "state": "draft", "version": 4,
  "ref": {"kind": "asset", "art": "", "id": "0199…", "label": "Presse 3"},
  "answers": {"name": "Erika", "menge": 12.5, "ok": "Ja", "halter": {"id": "0199…", "label": "Max Muster"}},
  "files": [{"id": "9a…", "server_id": "0199…", "key": "foto", "kind": "photo", "sha256": "…", "size": 52311}],
  "signatures": [{"key": "unterschrift", "signer": "Erika Muster", "signed_at": "2026-12-26T10:00:00+01:00",
                  "device_signed_at": "2026-12-26T07:12:00+01:00"}],
  "updated_at": "2026-12-26T10:00:00+01:00"
}
```

`state`: `draft`, `submitted`, `void`. `files[].id` ist die Kennung des Geräts; bei am PC angehängten Dateien die
des Servers. `files[].sha256` ist die Prüfsumme der **gesendeten** Datei (bei am PC angehängten Dateien die der
gespeicherten), hexadezimal; `size` ist die Größe des gespeicherten Bildes. `signed_at` ist die Serverzeit und gilt; `device_signed_at` steht „laut Gerät“ dabei.

## 5. Entwurf anlegen oder ändern: `PUT /forms/instances/{id}`

```json
{"document_id": "0199…", "revision": 3, "base_revision": 2, "version": 0,
 "ref": {"kind": "asset", "id": "0199…"},
 "answers": {"name": "Erika", "menge": 12.5, "ok": "Ja", "geprueft": true, "halter": "0199…"},
 "remove_files": []}
```

- `version: 0` legt an. `document_id` und `revision` sind dann Pflicht; `ref` je nach `refs`. Beim Ändern dürfen sie
  fehlen, aber nicht abweichen.
- `answers` ist immer der **ganze** Stand: Was fehlt, wird geleert. Fehlt `answers` ganz, bleiben die Antworten
  (z. B. nur `remove_files`).
- Werte: Text und Datum (`JJJJ-MM-TT`) als Zeichenkette, Zahl als Zahl, Haken als `true`/`false`, Auswahl als
  Zeichenkette oder Liste, Bezugsfeld als Kennung oder `{id,label}`.
- `remove_files`: Kennungen von Fotos. Unterschriften ersetzt man durch eine neue.
- Antwort 200: Stand plus `problems` (`[{key,text}]`, ungültige Werte sind **nicht** gespeichert), `ignored_keys`
  (unbekannte Felder), `sign_reset`. Pflichtfelder prüft erst die Abgabe.

## 6. Foto oder Unterschrift: `PUT /forms/instances/{id}/files/{fileID}`

Query: `key` (Feld), `kind` (`photo`|`sign`), `version`, bei `sign` zusätzlich `device_time` (RFC 3339, Zeitpunkt des
Unterschreibens am Gerät).

Körper bei `photo`: die Datei selbst, z. B. `Content-Type: application/octet-stream`.

Körper bei `sign` (JSON):

```json
{"png": "<PNG als Base64>",
 "answers": {"name": "Erika", "menge": 12.5, "ok": "Ja"},
 "photos": [{"id": "9a…", "sha256": "3f5a…"}]}
```

- `answers`: der ganze Stand, den die Person beim Unterschreiben gesehen hat (Werte wie in Abschnitt 5).
- `photos`: alle Fotos, die sie dabei gesehen hat (leer: `[]`), jedes genau einmal, je `id` (= `files[].id`, nicht
  `server_id`) und `sha256`
  (SHA-256, hexadezimal). Für eigene Fotos rechnet die App die Prüfsumme über **genau die gesendeten Bytes** – das
  geht ohne Verbindung; der Server rechnet Bilder um, verglichen wird trotzdem mit dem Gesendeten. Für am PC
  angehängte Fotos gilt `files[].sha256` aus dem Stand.
- Passt das nicht zum gespeicherten Stand, antwortet der Server `409 app_sign_stale` mit `current`: den Stand zeigen,
  klären und **neu unterschreiben lassen**. Die alte Unterschrift nie mit neuen Angaben erneut senden.

- Foto: JPEG oder PNG (der Server prüft den Inhalt), höchstens 20 MB, 12000 Pixel je Seite, 24 Megapixel; je Feld
  `max_photos`, je Formular 10 Fotos und 60 MB. Am Gerät verkleinern.
- Unterschrift: PNG, 10×10 bis 1600×800 Pixel, höchstens 300 KB, nicht leer. Jede Unterschrift frisch zeichnen:
  Dasselbe Bild in einem zweiten Feld oder Formular wird abgelehnt.
- Antwort 200: Stand plus `duplicate` (`true`: lag schon da), gegebenenfalls `sign_reset` und bei Fotos `problems`
  (Hinweise, auch zu gespeicherten Antworten, die nicht mehr gelten; ein Foto ändert keine Antworten).
- Höchstens 2 Uploads je Gerät und 4 am Server gleichzeitig: `429` bzw. `503` mit `app_busy` und `Retry-After`.
  Am besten eine Datei nach der anderen senden.
- Wiederholung: dieselbe `fileID` mit **demselben Bild** liefert 200, auch mit alter `version` und auch nach der
  Abgabe. Die Datei deshalb bis zur Bestätigung unverändert aufheben (nicht neu kodieren). Andere Bytes: 409.

## 7. Abgeben: `POST /forms/instances/{id}/submit`

```json
{"version": 6}
```

Antwort 200: Stand mit `state: "submitted"`, `already` (`true`: war schon abgegeben oder storniert – `state` ansehen)
und `no_copy` (`true`: Die Kopie am Bezug wurde nicht abgelegt, weil dort das Recht fehlt). Abgegeben wird genau
einmal, auch bei gleichzeitigen Wiederholungen.

## 8. Fehler

Form: `{"error": "Text für die Anzeige", "code": "…"}`, bei Konflikten zusätzlich `current` (Stand aus Abschnitt 4).

| Status | `code` | Bedeutung | Was die App tut |
|---|---|---|---|
| 401 | `app_unauthorized`, `app_revoked` | Anmeldung | wie bei den anderen Wegen |
| 403 | `app_no_permission` | Recht fehlt, fremde Abteilung, Anlage im Bau gesperrt | Entwurf behalten, Meldung zeigen |
| 404 | `app_forms_disabled` | Ausfüllformulare sind ausgeschaltet | Entwurf behalten |
| 404 | `app_not_found` | Formular bzw. Entwurf gibt es nicht (z. B. am PC verworfen) | nachfragen; neu nur mit neuer Kennung und `version: 0` |
| 409 | `app_version_conflict` | anderswo geändert; `current` | beide Stände zeigen, dann mit `current.version` senden |
| 409 | `app_form_closed` | schon abgegeben oder storniert; `current` | lokalen Entwurf abschließen |
| 409 | `app_form_withdrawn` | Vorlage zurückgezogen; `current` | Entwurf behalten, Meldung zeigen |
| 409 | `app_form_outdated` | Fassung zu alt für einen neuen Entwurf | Vorlagen neu laden, Antworten behalten |
| 409 | `app_sign_stale` | unterschrieben wurde ein anderer Inhalt; `current` | zeigen, neu unterschreiben |
| 409 | `app_file_conflict` | andere Datei unter derselben `fileID` | neue `fileID` |
| 409 | `app_conflict` | dieselbe Once läuft noch (`Retry-After`) oder gehört woanders hin | später bzw. neue Once |
| 409 | `app_read_only` | Spiegelserver | an den Hauptserver |
| 413 | `app_too_large` | Datei oder Anfrage zu groß | verkleinern |
| 422 | `app_invalid_input` | Angaben nicht lesbar, Bezug nicht erlaubt oder nicht vorhanden, Fassung unbekannt | Meldung zeigen |
| 422 | `app_file_rejected` | Datei abgelehnt (Art, Anzahl, Größe, leere oder wiederverwendete Unterschrift); `current` | Meldung zeigen, neue `fileID` |
| 422 | `app_form_incomplete` | Pflichtangaben fehlen; `problems`, `current` | ergänzen, erneut senden |
| 429, 503 | `app_busy` | zu viele Uploads gleichzeitig | nach `Retry-After` wiederholen |
| 426 | `app_outdated` | App zu alt | aktualisieren |
| 503 | `app_unavailable`, `app_maintenance` | vorübergehend | später unverändert wiederholen (gleiche Once) |

## 9. Konflikt und Wiederholung

- **Verbindung abgebrochen, Antwort unbekannt:** denselben Aufruf unverändert mit derselben Once wiederholen. Auch
  mit neuer Once entsteht nichts doppelt (Entwurf über `{id}`, Datei über `{fileID}`, Abgabe über den Zustand).
- **409 beim Entwurf:** `current.answers` neben die eigenen legen. Nach der Entscheidung der Person den ganzen Stand
  mit `current.version` und neuer Once senden.
- **409 beim Foto:** `current.version` übernehmen und das Foto mit gleicher `fileID` und neuer Once erneut senden.
- **409 bei der Unterschrift:** `app_version_conflict` nur dann mit neuer Version wiederholen, wenn Antworten und Fotos
  in `current` denen entsprechen, die mit der Unterschrift gespeichert sind; sonst neu unterschreiben lassen.
- Am PC kann derselbe Entwurf weiterbearbeitet und verworfen werden. Die App verwirft nicht über die Schnittstelle.
