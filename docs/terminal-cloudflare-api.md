# Zugang eines Terminals über Cloudflare (Schnittstelle für die Terminal-Software)

Ab PDH-Server 0.82.534. Ein gekoppeltes Terminal außerhalb des Firmennetzes erreicht das PDH über einen eigenen Namen bei Cloudflare
(zum Beispiel `terminal.meine-domain.de`). Es weist sich dort mit einem eigenen **Dienst-Token** aus und im PDH wie bisher mit seiner
Kopplung. Beides muss zum selben Terminal gehören.

**Stand:** Der Server ist fertig und gegen eine nachgebaute Cloudflare-Schnittstelle geprüft. Mit einem echten Konto und an einem echten
Raspberry Pi ist der Weg noch nicht geprüft.

## 1. Merken, dass ein Zugang wartet

`GET /api/terminal/v1/device` (wie bisher, mit `Authorization: Bearer <Geräte-Geheimnis>`) liefert zusätzlich das Feld `cloudflare`:

```json
"cloudflare": {"state": "abholen", "version": 1, "expires_at": "2027-03-31T08:00:00Z", "host": "terminal.meine-domain.de", "open": true}
```

| Feld | Bedeutung |
|---|---|
| fehlt oder `null` | Zurzeit ist kein Zugang bekannt (auch bei einer Störung am Server). Hat das Terminal ein Geheimnis gespeichert, mit Schritt 2 nachfragen; **gelöscht wird es nur nach der Antwort 404**. |
| `state` | `abholen` = ein Geheimnis wartet; `fertig` = das Terminal hat das neueste bestätigt; `pausiert` = der Token war bei Cloudflare abgeschaltet und gilt erst nach einer Freigabe im PDH wieder (gespeichertes Geheimnis behalten, es gibt keines zum Abholen) |
| `version` | steigt bei jedem neuen Geheimnis |
| `host` | Name bei Cloudflare; nur an diesen Namen gehen die Kopfzeilen |
| `open` | `false` = der Zugang ist ausgeschaltet oder ruht, oder dieses Terminal lässt der Eingang noch nicht herein |

## 2. Abholen und bestätigen

`POST /api/terminal/v1/cloudflare` mit `Authorization: Bearer <Geräte-Geheimnis>`

1. Mit leerem Inhalt oder `{}` abholen. Bei `state` = `abholen` stehen zusätzlich `client_id` und `client_secret` in der Antwort.
2. Beides dauerhaft und nur für den Dienst lesbar ablegen (Datei mit Rechten 0600). Nie ins Protokoll schreiben.
3. Danach mit `{"confirmed": <version>}` bestätigen. Das PDH löscht dann seine Kopie. Bis dahin lässt sich das Geheimnis erneut abholen.

Bei einer Erneuerung bleibt die `client_id` gleich, das bisherige Geheimnis gilt noch 30 Tage. Deshalb erst das neue ablegen, dann
bestätigen, dann das alte verwerfen.

| Antwort | Bedeutung | Was das Terminal tut |
|---|---|---|
| 200 | in Ordnung | siehe oben |
| 400 | Inhalt nicht lesbar | Fehler im Programm |
| 401 | Geräte-Geheimnis ungültig oder inzwischen entkoppelt | neu koppeln |
| 403 | nicht über einen sicheren Weg | im Haus über `https`, über das Tailnet oder über den eigenen Terminal-Namen abrufen |
| 404 | kein Zugang freigegeben | gespeichertes Geheimnis löschen |
| 429 | zu viele Fehlversuche | einige Minuten warten |
| 409 | bestätigte Version ist nicht mehr die neueste | noch einmal abholen |
| 5xx | Server gerade nicht bereit (auch Spiegelserver, Wartung) | später erneut, höchstens einmal je Minute |

## 3. Über Cloudflare verbinden

- **Jede** Anfrage an `https://<host>/…` trägt `CF-Access-Client-Id: <client_id>` und `CF-Access-Client-Secret: <client_secret>`, auch
  Bilder, Skripte und die Dauerverbindung `/terminal/events`.
- Die Kopfzeilen gehen **nur** an genau diesen Namen und nur über `https`, nie an eine andere Adresse.
- Einer Weiterleitung auf `*.cloudflareaccess.com` **nicht folgen**: Cloudflare hat das Geheimnis dann nicht angenommen.
- Zuerst meldet sich das Terminal wie bisher mit `POST /terminal/geraet` und seinem Geräte-Geheimnis an. Erst mit dieser Sitzung öffnet das
  PDH die Seiten. Ohne sie antwortet es unter diesem Namen mit einer Fehlerseite.
- Eine Browser-Oberfläche kann die Kopfzeilen nicht für alle Anfragen selbst setzen. Dafür braucht das Terminal einen kleinen Vermittler
  auf dem Gerät oder eine Browser-Erweiterung; das ist Sache der Terminal-Software.
- Neu koppeln braucht einen neuen Zugang. Koppeln selbst geht nicht über diesen Namen.

## 4. Karten

Mit Karte anmelden geht auf diesem Weg nur, wenn ein Administrator unter Netzwerk › Tailnet die zweite Stufe eingeschaltet hat. Sonst lehnt
das PDH mit einem Hinweis ab; das Kennwort geht immer.
