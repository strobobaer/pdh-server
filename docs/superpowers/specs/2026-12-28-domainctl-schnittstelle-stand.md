# Schnittstelle zwischen domainctl und PDH

Beschreibt den gebauten Stand: PDH 0.82.463 (28.12.2026) und domainctl auf dem Zweig `pdh-kopplung`.
Ersetzt den Entwurf vom 27.12.2026. Pakete 1 bis 3 sind auf beiden Seiten gebaut. Die **Kopplung** und
`/pdh/lebt` sind in domainctl fertig und fehlen im PDH noch. Danach kommen Paket 4 und 5.

**Gilt nur für das PDH zu Hause.** Ab Werk ist die Schnittstelle aus.

**Geprüft:** domainctl gegen das PDH-Programm 0.82.463 mit leerer Test-Datenbank und nachgebauter
Domäne (`internal/web/pdh_echt_test.go`). **Noch nicht geprüft:** beide echten Geräte zusammen,
Nextcloud, Spiegel und Wartung am echten PDH.

## Grundsatz

- domainctl fragt, das PDH antwortet. Das PDH meldet sich nie bei der Domäne und hat dort keine Rechte.
- Regeln, Zuordnungen, Vorschau und Protokoll des Abgleichs liegen in domainctl. Das PDH prüft
  trotzdem jede Änderung selbst.
- Eingeschaltet und der Schlüssel erzeugt wird im PDH unter **Verwaltung → domainctl**
  (`/admin/domainctl`). Der Schlüssel beginnt mit `pdhd_`. Beim Koppeln sieht ihn niemand, sonst wird er einmal gezeigt. Ein neuer macht den
  alten ungültig. Das PDH speichert nur seine Prüfsumme.

## Zugang

- Basis `/api/directory/v1`, nur HTTPS, `Authorization: Bearer <Schlüssel>`.
- Nur aus dem eigenen Netz oder über Tailscale. Über den Cloudflare-Tunnel oder Tailscale Funnel kommt
  404. In domainctl gehört also die Adresse des PDH im eigenen Netz hinein. domainctl selbst nimmt nur
  private Adressen an, auch keine von Tailscale.
- Steht auf dem PDH-Server ein Proxy davor, setzt er genau **eine** Adresse in `X-Forwarded-For` und
  `X-Forwarded-Proto: https`. Ein Proxy auf einem anderen Gerät geht nicht. Eine Webadresse aus
  domainctl taugt hier deshalb nicht.
- domainctl sendet kein `Forwarded`, `Via`, `X-Forwarded-For` oder `X-Real-IP`.
- Loopback ohne Weiterleitungs-Kopfzeilen gilt als fremd.

## Kopplung (im PDH noch zu bauen)

Ersetzt das Abtippen des Schlüssels. Vorgaben der Person vom 28.12.2026:

- Koppeln wird auf **beiden** Seiten aktiviert. Das Fenster ist je Seite **120 Sekunden** offen.
- Eine aktive Kopplung lässt sich nur lösen und neu koppeln, wenn beide Seiten das innerhalb von
  120 Sekunden bestätigen.
- Ohne Lebenszeichen: nach **24 Stunden** Warnung und ein Ticket für die IT im PDH, nach **5 Tagen**
  endet die Kopplung von selbst.
- Nach einer Neuinstallation darf ein Administrator die Kopplung allein löschen.
- Aktivieren, Lösen und Löschen gehen nur als **Administrator mit 2FA**.
- Das Ende einer Kopplung macht nur Schlüssel und Geräteliste ungültig. Benutzer werden weder gelöscht
  noch gesperrt, Verknüpfungen bleiben.

### Zustände im PDH

| Zustand | Knöpfe unter „Verwaltung → domainctl“ | `POST /kopplung` |
|---|---|---|
| nicht gekoppelt | „Koppeln aktivieren“ | 404 |
| Fenster offen | Code und Restzeit, „Abbrechen“ | prüft den Beweis |
| gekoppelt | „Kopplung lösen“, „Allein löschen“ (Bedingung unten) | 409 mit `feld: "kopplung"` |

Gekoppelt gibt es weder „Koppeln aktivieren“ noch „Neuer Schlüssel“. Ein alter Schlüssel von Hand zählt
nicht als gekoppelt. Beim ersten Koppeln wird er ungültig.

**Code:** 16 Zeichen aus `ACDEFHJKMNPQRTUVWXY3479`, gezeigt als `ACDE-FHJK-MNPQ-RTUV`, aus dem sicheren
Zufall des Systems. Gilt einmal, nur im Fenster, liegt nur im Arbeitsspeicher. Nach 5 falschen Beweisen
schließt sich das Fenster.

### Beweis

Der Code geht nie über die Leitung. Beide Seiten zeigen nur, dass sie ihn kennen:

```
schluessel = "domainctl-pdh" + 0x00 + geheimnis
frage      = HMAC-SHA256(schluessel, pfad + " anfrage" + 0x00 + hex(SHA256(anfrage)))
antwort    = HMAC-SHA256(schluessel, pfad + " antwort" + 0x00 + hex(SHA256(anfrage)) + 0x00 + hex(SHA256(antwort)))
```

- `anfrage` und `antwort` sind die Bytes des Bodys, genau wie übertragen.
- `pfad` ist `/kopplung` oder `/kopplung/zertifikat`, ohne `/api/directory/v1`.
- `geheimnis` ist beim Koppeln der Code ohne Bindestriche in Großbuchstaben. Danach ist es
  `hex(SHA256(Schlüssel))`, klein geschrieben, denn mehr hat das PDH nicht.
- Beide Werte stehen als Hex, klein, in der Kopfzeile `Domainctl-Beweis`. Verglichen wird in konstanter
  Zeit, bevor der Body gelesen wird. Kein `Authorization`.

Probe zum Vergleichen, Code `ACDE-FHJK-MNPQ-RTUV`, Pfad `/kopplung`, Anfrage `{"a":1}`, Antwort `{"b":2}`:

```
frage   = 2cced33da3cb9c40e0d94fe64c3fc9e10af25ada8201b658f7f1f45a70bb469f
antwort = b21387f26d9fcd17de0676a84fdbc492cc424999ea8414e48b5238576818af53
```

### POST /kopplung

```json
{"schnittstelle":1,"geraet":"dc1","abdruck":"<SHA-256 des Zertifikats, das domainctl sieht>",
 "name":"192.168.1.20","port":443,"zufall":"…","bestaetigt":false}
```

Das PDH vergleicht `abdruck` mit seinem eigenen Zertifikat. Es steht hinter nginx, holt es sich also
selbst: Verbindung zu `127.0.0.1:<port>` mit `name` als SNI (bei einer IP ohne SNI), Prüfung der Kette aus,
SHA-256 über das ganze erste Zertifikat. Nie zu einem anderen Ziel als Loopback verbinden.

| Fall | Antwort |
|---|---|
| Beweis stimmt, Zertifikat ist das eigene | 200 `{"schluessel":"pdhd_…"}`, gekoppelt, Fenster zu |
| Beweis stimmt, eigenes Zertifikat nicht feststellbar | 200 `{"unklar":true}`, Fenster beginnt **einmal** neu |
| wie oben, aber `bestaetigt: true` | 200 `{"schluessel":"pdhd_…"}`. Ein Mensch hat verglichen |
| Zertifikat ist ein anderes | 409 `feld: "abdruck"`, auch bei `bestaetigt: true`. Jemand sitzt dazwischen |
| schon gekoppelt | 409 `feld: "kopplung"` |
| Beweis falsch | 403, zählt als Fehlversuch |
| kein Fenster offen | 404 |
| Spiegel oder Wartung | 503 |

Jede 200 trägt den Beweis der Antwort. Das Einschalten der Schnittstelle gehört zum Koppeln dazu.

### POST /kopplung/zertifikat

Gleicher Aufbau, nur wenn gekoppelt, Geheimnis ist `hex(SHA256(Schlüssel))`. Nach einem neuen Zertifikat
oder einer neuen Adresse fragt domainctl damit, ob es noch dasselbe PDH ist. Der Schlüssel geht dabei
nicht hinaus. Antwort 200 `{}` oder `{"unklar":true}`, sonst 403, 404 und 409 wie oben.

### PUT /geraete

`{"schluessel":"dclb_…","geraete":[{"name":"dc1","adresse":"https://10.0.0.5:8080/pdh/lebt","abdruck":"…"}]}`

Kommt direkt nach dem Koppeln und bei jeder Änderung, mit dem normalen `Bearer`-Schlüssel. Ersetzt die
ganze Liste. Eine leere Liste heißt: nicht mehr prüfen. Antwort 200 oder 204. Der `dclb_`-Schlüssel gilt nur für
`/pdh/lebt`, das PDH speichert ihn verschlüsselt. Nur private Adressen und genau diesen Pfad annehmen.

### POST /kopplung/loesen

`{"rest":118}` mit `Bearer`-Schlüssel. domainctl fragt ab der Bestätigung alle 2 Sekunden, höchstens
120 Sekunden lang.

- Hat im PDH in den letzten 120 Sekunden jemand „Kopplung lösen“ bestätigt: 200 `{"geloest":true}`.
  Schlüssel und Geräteliste sind weg. Denselben Schlüssel beantwortet das PDH hier noch 10 Minuten lang mit
  `{"geloest":true}`, falls die Antwort verloren ging. Für alles andere gilt er nicht mehr.
- Sonst 202 `{"geloest":false}`. Das PDH zeigt „domainctl möchte die Kopplung lösen“ und `rest`.

Das PDH löst nie, bevor domainctl gefragt hat. Läuft die Zeit ab, bleibt die Kopplung.

### Lebenszeichen, 24 Stunden und 5 Tage

Beide Seiten zählen für sich. domainctl fragt jede Minute `GET /stand`, auch wenn der Abgleich aus ist.
Das PDH fragt jede Minute alle Geräte unter `/pdh/lebt`.

- Als Lebenszeichen zählt jede richtige Antwort **eines** Geräts und jede gültige Anfrage von domainctl.
- Gezählt wird nur Zeit, in der die eigene Seite lief und gefragt hat. War das PDH selbst eine Woche aus,
  darf es danach nicht sofort trennen.
- 24 Stunden: Warnung und **genau ein** Ticket für die IT. 5 Tage: Kopplung endet, Eintrag ins Ticket.
- „Kopplung allein löschen“ geht nur, wenn in diesem Moment kein Gerät richtig antwortet: nicht
  erreichbar, anderes Zertifikat, 401 oder 404. Sonst gilt: gemeinsam lösen.
- Nach dem Ende einer Kopplung bekommt domainctl 401. Es fragt dann nur noch stündlich.

### GET /pdh/lebt in domainctl

`Authorization: Bearer dclb_…`, je Gerät einzeln. Das Zertifikat wird gegen den Fingerabdruck aus `PUT /geraete`
geprüft, nicht gegen eine Stelle.

- 200 `{"geraet":"dc1","hauptgeraet":true,"domaene":true,"anmeldung":false}`. `domaene`: Samba läuft.
  `anmeldung` bleibt bis Paket 5 `false`.
- 401 Schlüssel falsch, 404 nicht gekoppelt, 503 Zustand unbekannt.

## Antworten

| Code | Bedeutung | Was domainctl tut |
|---|---|---|
| 304 | nichts geändert | arbeitet mit dem letzten Stand |
| 401 | Schlüssel fehlt oder ist falsch | fragt nicht weiter, bis ein neuer eingetragen ist |
| 403 | geschützt, nicht verknüpft oder Sperre aus dem PDH | überspringt die Person und meldet es |
| 404 | aus, fremde Herkunft oder unbekannte Adresse | meldet alle drei Möglichkeiten |
| 409 | Wert gibt es schon, oder anders verknüpft | überspringt die Person und meldet es |
| 412 | `stand` fehlt oder ist veraltet | liest beim nächsten Lauf neu |
| 422 | Angabe ungültig oder unbekanntes Feld | überspringt die Person und meldet es |
| 429 | zu viele Fehlversuche, mit `Retry-After` | versucht es jede Minute wieder, das zählt nicht als Fehlversuch |
| 503 | Spiegel oder Wartung, nur beim Schreiben | ändert nichts und meldet es |

Fehler sehen immer so aus: `{"fehler": "deutscher Satz", "feld": "mail"}`. `feld` kann fehlen. Alle
Antworten tragen `Cache-Control: no-store`.

## GET /stand

```json
{
  "schnittstelle": 1,
  "version": "0.82.463",
  "server": "feste Kennung dieser PDH-Datenbank",
  "schreibbar": true,
  "benutzer": [
    {
      "id": "0190…", "stand": "a1b2c3", "konto": "anna",
      "vorname": "Anna", "nachname": "Beispiel", "mail": "anna@example.org",
      "zustand": "aktiv", "rolle": "technician", "gruppen": ["0190…"],
      "geschuetzt": false, "kennung": "", "nextcloud": "anna"
    }
  ],
  "rollen":  [{"key": "technician", "name": "Techniker", "geschuetzt": false}],
  "gruppen": [{"id": "0190…", "name": "Elektro"}]
}
```

- `zustand`: `aktiv`, `gesperrt` oder `kopie`. `mail` und `kennung` sind leer, wenn nicht vorhanden.
- `stand` ändert sich mit jedem gezeigten Feld.
- `ETag` und `If-None-Match`: unverändert heißt 304.
- `server` ist im Verbund auf beiden Servern gleich. `schreibbar` ist am Spiegel und während einer
  Wartung `false`.
- Systemkonten, Bots, Terminals und Externe fehlen. Abgeschaltete Gruppen auch.

### Geschützt

Unbedenklich sind nur Rechte der täglichen Arbeit aus einer festen Liste. Jedes andere Recht schützt,
auch jedes künftige. Geschützt sind außerdem Konten mit Zusatzrolle, mit „Nur SSO“-Ausnahme
(Notfall-Konto) und „Administrator in Nextcloud“. Alle schreibenden Adressen lehnen sie mit 403 ab.

domainctl wertet nur `geschuetzt` aus. Unter „Zuordnen“ steht, wer deshalb fehlt.

## POST /benutzer

`{"kennung","konto","vorname","nachname","mail"}` legt eine Kopie an und verknüpft sie.

- 201: neu angelegt. 200: Die Kennung war schon verknüpft, geändert wurde nichts. Dann wartet die
  Person in domainctl auf die Vorschau.
- `kennung`: `objectGUID` mit Bindestrichen, klein geschrieben.
- `konto`: Pflicht, höchstens 50 Zeichen, ohne Leerzeichen.
- `vorname` und `nachname`: beide Pflicht, höchstens 100 Zeichen. domainctl bietet die Kopie sonst gar
  nicht an.
- `mail` darf leer sein.
- 409, wenn Konto oder E-Mail schon vorkommt, auch über Kreuz (Konto gegen E-Mail).
- Rolle `viewer`, sonst eine andere nicht geschützte. Kein Passwort.

## PATCH /benutzer/{id}

Pflicht ist `If-Match: "<stand>"`. Felder: `vorname`, `nachname`, `mail`, `gesperrt`, `rolle`, `gruppen`.
Es ändern sich alle geschickten oder keines. Antwort: der Benutzer wie in `/stand`, neuer Stand im `ETag`.

- Nur verknüpfte Konten, sonst 403. `konto` lässt sich nicht ändern.
- `rolle` und `gruppen` nur mit Werten aus `/stand`: unbekannt 422, geschützte Rolle 403.
- `gruppen` ersetzt die Zugehörigkeit zu allen aktiven Gruppen.
- `gesperrt: true` beendet Sitzungen, Schlüssel, App-, Terminal-, Messenger- und VPN-Zugänge. Sie
  kommen beim Entsperren nicht zurück. VPN lässt sich im PDH wieder einschalten.
- `gesperrt: false` hebt nur Sperren auf, die über die Schnittstelle kamen. Sonst 403 mit
  `feld: "gesperrt"`. Eine Kopie bleibt danach eine Kopie.

domainctl schickt eine Sperre immer allein und vor allem anderen. So hält eine doppelte E-Mail sie
nicht auf.

## PUT und DELETE /benutzer/{id}/verknuepfung

`PUT {"kennung"}` verknüpft, `DELETE` löst. 409, wenn eine Seite schon anders verknüpft ist. Kein
`If-Match` nötig. Beide antworten mit 200 und dem Benutzer.

## Sperren, die im PDH aufgehoben werden

Mit 0.82.464 (im Bau) kann ein Administrator eine Sperre aus der Schnittstelle auch im PDH aufheben.
domainctl liest vor jedem Schreiben neu und verhält sich so:

| Lage in der Domäne | Folge |
|---|---|
| Konto dort noch gesperrt | domainctl sperrt im PDH wieder und schreibt den Grund dazu. Sperren gewinnt |
| Konto dort frei | bleibt im PDH frei |
| Konto dort gelöscht | bleibt im PDH frei. Die Person im PDH hat entschieden |
| domainctl ist ausgefallen | bleibt im PDH frei, bis domainctl wieder läuft |

## Freischalten einer Kopie

Geht nur im PDH. Danach ist sie keine Kopie mehr, und die zugeordneten Rollen und Gruppen gelten.

## Offen in Paket 1 bis 3

- **Verknüpfung eines geschützten Kontos lösen:** Wird eine verknüpfte Person im PDH später geschützt,
  lehnt es auch `DELETE` ab. domainctl löst dann nur seine Seite. Im PDH fehlt noch ein Knopf dafür.

## Paket 4: Ausfall und Übernahme (im PDH noch zu bauen)

Adresse, Schlüssel und Fingerabdruck der Geräte kommen aus `PUT /geraete`, die Antwort steht oben.

- Nach 24 Stunden ohne Lebenszeichen kommen Warnung und genau ein Ticket. Es nennt, ob das Hauptgerät fehlt
  oder beide. Das ersetzt die fünf Minuten aus dem Entwurf.
- Fehlt nur das Hauptgerät und das zweite antwortet, zeigt das PDH das an, zählt es aber nicht als Stille.
- Solange das Ticket offen ist, kommt kein zweites dazu, auch nicht vom Spiegel. Ist domainctl wieder da,
  vermerkt das PDH Uhrzeit und Dauer. Geschlossen wird es von Hand.
- Übernommen wird nur per Knopf, durch das lokale Notfall-Konto. Der Knopf ist da, sobald kein Gerät
  antwortet, er wartet **nicht** auf die 24 Stunden. „Kennwort bei Ausfall des Anbieters öffnen“
  (`sso_only.go`) bleibt dafür aus.

## Nachtrag PDH (28.12.2026): Zeiten einstellbar

Vorgabe des Anwenders: **Warnzeit** und **Zeit bis zum Ticket** sind im PDH getrennt einstellbar (Verwaltung → domainctl).
Vorgabe je 24 Stunden. Festlegung Claude: je 5 Minuten bis 4 Tage, das Ticket nie vor der Warnung. Das Ende der
Kopplung nach 5 Tagen bleibt fest, weil beide Seiten dafür gleich zählen müssen. domainctl zählt für sich weiter.

## Paket 5: Anmeldung und Reservepasswort (noch nicht gebaut)

| Angabe | Stand |
|---|---|
| Kennung `sub` | fest: dieselbe `objectGUID` wie `kennung` |
| Anmeldedienst | fest: domainctl selbst, OpenID Connect, nur auf dem Hauptgerät |
| Prüfwert | fest: `PUT /benutzer/{id}/pruefwert {"bcrypt":"…"}` und `DELETE`. Gilt nur, solange die Übernahme per Knopf läuft. Beim Sperren und beim Lösen der Verknüpfung löscht das PDH ihn sofort. Nie für Konten mit Verwaltungsrechten |
| Aussteller (`issuer`) und Name dafür | **offen** |
| `client_id`, Geheimnis, Rücksprung-Adresse | **offen** |
| Umfang (`scope`) und weitere Angaben zur Person | **offen** |
| Zertifikat für den Namen | **offen**, voraussichtlich Let's Encrypt über „Webadressen“ |
