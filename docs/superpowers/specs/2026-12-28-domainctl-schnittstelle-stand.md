# Schnittstelle zwischen domainctl und PDH

Beschreibt den gebauten Stand: PDH 0.82.463 (28.12.2026) und domainctl auf dem Zweig `pdh-abgleich`.
Ersetzt den Entwurf vom 27.12.2026. Pakete 1 bis 3 sind auf beiden Seiten gebaut, 4 und 5 noch nicht.

**Gilt nur für das PDH zu Hause.** Ab Werk ist die Schnittstelle aus.

**Geprüft:** domainctl gegen das PDH-Programm 0.82.463 mit leerer Test-Datenbank und nachgebauter
Domäne (`internal/web/pdh_echt_test.go`). **Noch nicht geprüft:** beide echten Geräte zusammen,
Nextcloud, Spiegel und Wartung am echten PDH.

## Grundsatz

- domainctl fragt, das PDH antwortet. Das PDH meldet sich nie bei der Domäne und hat dort keine Rechte.
- Regeln, Zuordnungen, Vorschau und Protokoll des Abgleichs liegen in domainctl. Das PDH prüft
  trotzdem jede Änderung selbst.
- Eingeschaltet und der Schlüssel erzeugt wird im PDH unter **Verwaltung → domainctl**
  (`/admin/domainctl`). Der Schlüssel beginnt mit `pdhd_` und wird einmal gezeigt. Ein neuer macht den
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

## Paket 4: Warnung und Störung bei einem Ausfall (noch nicht gebaut)

Was das PDH von domainctl braucht:

| Angabe | Stand |
|---|---|
| Adresse | fest: `GET https://<gerät>:8080/pdh/lebt`, auf jedem Gerät einzeln, IPv4 oder IPv6 |
| Antwort | fest: 200 mit `{"geraet":"dc1","hauptgeraet":true,"anmeldung":true}` |
| Zertifikat | fest: Jedes Gerät stellt sich selbst eines aus, keine gemeinsame Stelle. Das PDH merkt sich je Gerät den SHA-256-Fingerabdruck des ganzen Zertifikats, den ein Mensch bestätigt hat. Ändert er sich, zählt das als eigene Warnung, nicht als Ausfall |
| Schlüssel | **offen.** Der Schlüssel `pdhd_…` geht nicht, denn das PDH hat von ihm nur die Prüfsumme. Vorschlag: domainctl erzeugt einen eigenen, der nur für `/pdh/lebt` gilt. Die Person trägt ihn im PDH ein |
| Bedeutung von `anmeldung` | **offen**, hängt an Paket 5. Bis dahin `false` |

Die Adresse gibt es in domainctl noch nicht, sie antwortet mit 404.

Regeln aus dem Entwurf, unverändert:

- Das PDH fragt jede Minute alle eingetragenen Geräte. Nach fünf Minuten ohne Antwort: Warnung und
  **genau eine** Störung. Sie nennt, ob das Hauptgerät fehlt oder beide.
- Solange sie offen ist, kommt keine zweite dazu, auch nicht vom Spiegel. Ist domainctl wieder da,
  vermerkt das PDH Uhrzeit und Dauer. Geschlossen wird sie von Hand.
- Übernommen wird nur per Knopf, durch das lokale Notfall-Konto. „Kennwort bei Ausfall des Anbieters
  öffnen“ (`sso_only.go`) bleibt dafür aus.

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
