# PDH-App: Einrichten per QR-Code

Ab Server 0.82.544. Code: `internal/web/app_setup_code.go`.

## Ablauf

1. Die Person ist am PC angemeldet und zeigt auf „App installieren“ den QR-Code an.
2. Der QR-Code enthält `https://<Server>/app/setup[?k=…]#c=<Code>`. Der Code hat 32 Zeichen (`A–Z a–z 0–9 _ -`). Er steht
   hinter `#`, damit der Browser ihn nicht an den Server sendet.
3. Liest ihn die Kamera statt der App, übergibt die Seite ihn mit `pdh://setup?d=<Server>&c=<Code>` an die App.
4. Die App fragt `GET /api/app/v1/server`, zeigt den Server zur Bestätigung und löst den Code ein.
5. Den Zugang holt sie danach wie nach einer Freigabe über `GET /api/app/v1/requests/{id}` ab.

Ältere Apps lesen aus beiden Formen nur die Serveradresse und fragen den Zugang wie bisher an.

## `POST /api/app/v1/setup`

Ohne Token, aber signiert mit dem neuen Geräteschlüssel (`X-PDH-Ts`, `X-PDH-Nonce`, `X-PDH-Sig`).

```json
{"code":"…","device_label":"Apple iPhone","platform":"ios","app_version":"1.7.0","public_key":"<SPKI, base64url>"}
```

Antwort 200: `{"request_id":"…","status":"approved","confirm_code":"123456","user":"Erika Muster"}`. Ging die Antwort verloren,
bekommt dasselbe Telefon (gleicher Schlüssel) sie auf dieselbe Anfrage noch einmal.

| Status | `code` | Bedeutung |
| --- | --- | --- |
| 401 | `app_unauthorized` | Signatur oder Uhrzeit falsch |
| 403 | `app_setup_off` | Einrichten per QR-Code ist ausgeschaltet |
| 403 | `app_no_permission` | Der Person fehlt „App: nutzen“ |
| 409 | `app_conflict` | Der Schlüssel gehört schon zu einem Gerät: neuen erzeugen und noch einmal senden, der Code gilt weiter |
| 409 | `app_read_only` | Spiegelserver |
| 422 | `app_setup_invalid` | Code unbekannt, abgelaufen oder benutzt |
| 422 | `app_invalid_input` | Angaben ungültig |
| 429 | `app_rate_limited` | zu viele Fehlversuche von dieser Adresse |
| 503 | `app_maintenance`, `app_unavailable` | später noch einmal |

## Regeln

- Ein Code gilt zehn Minuten und für ein Telefon. Ein neuer ersetzt den offenen der Person; gespeichert wird nur der Hash.
- Beendet jemand alle Anmeldungen der Person (Kennwort geändert, Ersatzcode, Zurücksetzen), gilt der Code nicht mehr.
- Das Gerät darf alle Vorgangsarten; es gelten immer die Rechte der Person. Team-Geräte gehen nur über die Freigabe.
- „Mit zweitem Faktor“ gilt das Gerät nur, wenn die Sitzung am PC ihn hatte.
