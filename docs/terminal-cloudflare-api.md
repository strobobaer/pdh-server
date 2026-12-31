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
| `host` | Name bei Cloudflare; nur an diesen Namen gehen die Kopfzeilen. **Leer = zurzeit kein Name bekannt, nie ein Wechsel**: Gespeicherten Namen und Geheimnis behalten; ein wartendes Geheimnis erst abholen, wenn ein Name dasteht. Ein Geheimnis gilt nur für den Namen, mit dem es abgeholt wurde: Nennt das PDH später einen anderen (nicht leeren), braucht das Terminal ein neues (im PDH „Erneuern“) |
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
- In `X-Terminal-Route` steht auf diesem Weg `cloudflare` (ab PDH-Server 0.82.536; ältere übergehen den Wert). Er ist nur Anzeige.

### Gesperrt oder entkoppelt (ab PDH-Server 0.82.536)

Der Eingang weist alles ab, was nicht herein darf: mit **403** und einer kleinen HTML-Seite (beginnt mit `<title>PDH</title><h1>`). Daraus darf
das Terminal nichts löschen. Nur `GET /api/terminal/v1/device` mit `Authorization: Bearer …` antwortet anders, wenn das PDH den Zugang selbst
**endgültig gesperrt** hat:

```json
401 {"error": "Der Zugang dieses Terminals über Cloudflare ist im PDH gesperrt", "code": "cloudflare_gesperrt"}
```

- **Nur bei genau diesem `code`** löscht das Terminal, und **nur das Geheimnis, mit dem es diese Anfrage gestellt hat** (dieselbe
  `client_id`). Ein anderes, etwa ein inzwischen abgeholtes neues, bleibt.
- Eine 401 **ohne** diesen `code` gibt es auf demselben Weg auch: Der Zugang gilt, aber das Geräte-Geheimnis ist unbekannt oder entkoppelt.
  Allein deshalb löscht das Terminal sein Geheimnis für Cloudflare nicht.
- Den Text in `error` nie auswerten, er kann sich ändern.

Seine Kopplung kann im Haus noch gelten; darüber entscheidet erst die Antwort dort.
Bei 403 bleibt es unter anderem, wenn der Zugang nur abgelaufen (auch: abgelaufen und ersetzt) oder bei Cloudflare abgeschaltet ist, wenn für das Terminal schon ein neuer
Zugang gilt, wenn das Geheimnis zu einem anderen gekoppelten Terminal gehört oder wenn das PDH etwas davon gerade nicht lesen kann.

Verlassen kann sich das Terminal auf diese Antwort nicht. Sie kommt höchstens in der kurzen Zeit an, bis der Token bei Cloudflare aus der
Zugriffsregel genommen ist (meist unter einer Minute). War es das letzte freigegebene Terminal, schließt das PDH stattdessen den ganzen
Zugang; ab dann bleibt es bei 403, oder der Name ist nicht mehr erreichbar. In beiden Fällen erfährt es das Terminal erst beim nächsten
direkten Kontakt.

## 4. Karten

Mit Karte anmelden geht auf diesem Weg nur, wenn ein Administrator unter Netzwerk › Tailnet die zweite Stufe eingeschaltet hat. Sonst lehnt
das PDH mit einem Hinweis ab; das Kennwort geht immer.
