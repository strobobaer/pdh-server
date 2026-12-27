# Schnittstelle zwischen domainctl und PDH

Beschreibt, was das PDH für den Abgleich mit domainctl braucht. Gedacht zum Übernehmen in die
PDH-Sitzung. Stand: Entwurf vom 27.12.2026, geprüft gegen PDH 0.82.459. Im PDH ist noch nichts
davon gebaut.

Ergänzt am 27.12.2026 und vom Anwender bestätigt: Adressen nur aus dem eigenen Netz und über Tailscale;
Datensicherung und Core-Einstellungen zählen zu den geschützten Rechten. Reihenfolge: nach dem Designer-Umzug.

**Gilt nur für das PDH zu Hause.** Ohne Einschalten ändert sich an keinem PDH etwas.

## Kurz gesagt

- **domainctl fragt, das PDH antwortet.** domainctl holt sich den Stand, rechnet alle Änderungen
  aus und schreibt sie ins PDH zurück. Das PDH meldet sich nie bei der Domäne an und kennt keine
  Zugangsdaten dafür. Es kann dort also auch keine Rechte bekommen.
- Das PDH bekommt fünf kleine Adressen, eine Seite mit einem Schlüssel und den Zustand „Kopie“.
- Regeln, Zuordnungen, Vorschau und Protokoll des Abgleichs liegen in domainctl. Das PDH prüft
  trotzdem jede Änderung selbst.

## Paket 1: Zustand „Kopie“

Heute bedeutet `users.active = false` immer „gesperrt“, und `nextcloud_sync.go` sperrt dann auch das
Nextcloud-Konto. Eine Reservekopie aus domainctl braucht einen eigenen Zustand:

| Zustand | Anmelden im PDH | Nextcloud-Abgleich |
|---|---|---|
| aktiv | ja | wie heute |
| gesperrt | nein | sperrt das Konto, wie heute |
| Kopie | nein | fasst das Konto nicht an: weder anlegen noch sperren, auch keine Gruppen |

- Vorschlag: neue Spalte `users.directory_copy boolean NOT NULL DEFAULT false`, dazu
  `active = false`. So bleiben alle vorhandenen Abfragen auf `active` richtig.
- Überall, wo `active = false` als „gesperrt“ gelesen wird und etwas auslöst, die Kopie ausnehmen.
- **Vorsicht bei den Gruppen:** Am Ende eines Laufs nimmt `nextcloud_sync.go` jeden aus den
  PDH-Gruppen in Nextcloud, der nicht in der eigenen Mitgliederliste steht. Kopien müssen dort
  ausgenommen sein, sonst verliert die Person ihre Gruppen und Laufwerke.
- Eine Kopie zählt nicht als Benutzer in Auswahllisten und Benachrichtigungen.
- Freischalten geht nur in der Benutzerverwaltung des PDH: Rolle wählen, dann aktiv. Danach ist das
  Konto keine Kopie mehr. Ist „Nextcloud-Benutzer“ leer, fragt das PDH dabei: vorhandenes Konto
  eintragen oder ein neues anlegen? Sonst entsteht beim nächsten Lauf ein zweites Konto.

## Paket 2: Verknüpfung und Schlüssel

- Neue Tabelle für die Verknüpfung: `user_id` (eindeutig), `kennung` (eindeutig), Zeitpunkt. Die
  Kennung ist die `objectGUID` des Domänen-Kontos, klein geschrieben mit Bindestrichen. Sie bleibt
  beim Umbenennen gleich.
- Seite unter Verwaltung mit Schalter (Vorgabe aus) und **Schlüssel erzeugen**. Der Schlüssel hat
  mindestens 32 zufällige Byte, wird einmal gezeigt und nur als SHA-256 gespeichert. Ein neuer macht
  den alten ungültig. Eigenes Recht, zum Beispiel `system.directory_sync`.
- Der Schlüssel gilt nur für die Adressen unten, nirgends sonst. Er ist kein Benutzer und keine
  Sitzung.

## Paket 3: Die Adressen

Alle unter `/api/directory/v1`, nur über HTTPS, mit `Authorization: Bearer <Schlüssel>`. Ist der
Abgleich aus, antwortet alles mit 404. Antworten sind JSON mit `Cache-Control: no-store`. Zu viele
falsche Schlüssel: 429, wie bei der Anmeldung.

**Nur aus dem eigenen Netz und über Tailscale.** Anfragen aus dem Internet, auch über den Cloudflare-Tunnel, bekommen
404, auch mit richtigem Schlüssel. Hinter dem Tunnel kommt die Verbindung vom Server selbst: entscheidend ist die
wirkliche Herkunft der Anfrage, nicht die Gegenstelle der Verbindung; lässt sie sich nicht sicher bestimmen, gilt
die Anfrage als fremd.

### GET /stand

```json
{
  "schnittstelle": 1,
  "version": "0.82.460",
  "server": "feste Kennung dieser PDH-Datenbank",
  "schreibbar": true,
  "benutzer": [
    {
      "id": "0190…", "stand": "a1b2c3", "konto": "anna",
      "vorname": "Anna", "nachname": "Beispiel", "mail": "anna@example.org",
      "zustand": "aktiv", "rolle": "technician", "gruppen": ["0190…"],
      "geschuetzt": false, "kennung": "",
      "nextcloud": "anna"
    }
  ],
  "rollen":  [{"key": "technician", "name": "Techniker", "geschuetzt": false}],
  "gruppen": [{"id": "0190…", "name": "Elektro"}]
}
```

- `stand` ändert sich, sobald sich eines der gezeigten Felder ändert.
- `zustand`: `aktiv`, `gesperrt` oder `kopie`.
- `nextcloud` ist das eingetragene Nextcloud-Konto, sonst leer. Nur zum Anzeigen in domainctl.
- `geschuetzt: true` bei der Rolle `admin`, bei jeder Rolle mit Rechten zur Verwaltung von Benutzern,
  Rollen, SSO, Server, Datensicherung oder Core-Einstellungen, und bei allen Benutzern, die so ein Recht haben, auch
  über Einzelrechte.
- Systemkonten, Bots, Terminals und externe Konten fehlen in der Liste ganz.
- `server` ist im Verbund auf beiden Servern gleich. `schreibbar` ist auf dem Spiegel `false`.
- Mit `ETag` und `If-None-Match`: unverändert heißt 304. domainctl fragt jede Minute.
- Keine Passwörter, Hashes, Karten, Telefonnummern oder Personaldaten.

### POST /benutzer

Legt eine Kopie an und verknüpft sie: `{"kennung","konto","vorname","nachname","mail"}`. Zustand
immer `kopie`, niedrigste Rolle, kein Passwort (zufälliger, unbrauchbarer Hash). Antwort 201 mit dem
Benutzer wie in `/stand`.

- Gibt es Konto oder E-Mail schon, antwortet es mit 409 und nennt das Feld. Es verknüpft nie von
  selbst.
- `mail` darf leer sein. Im PDH ist die Spalte Pflicht und eindeutig, dafür braucht es einen
  Platzhalter, der nie als Empfänger benutzt wird und in `/stand` leer erscheint.
- Dieselbe `kennung` noch einmal: 200 mit dem vorhandenen Benutzer. So schadet ein wiederholter
  Aufruf nicht.

### PATCH /benutzer/{id}

Ändert nur die mitgeschickten Felder: `vorname`, `nachname`, `mail`, `gesperrt`, `rolle`, `gruppen`.
Pflicht ist `If-Match` mit dem `stand` von vorher. Passt er nicht mehr, kommt 412 und nichts ändert
sich.

- Nur verknüpfte Benutzer, sonst 403.
- `gesperrt: true` sperrt und beendet alle Sitzungen, Tokens und App-Zugänge. `gesperrt: false` hebt
  nur eine Sperre auf, die über diese Schnittstelle kam. Eine Kopie wird dadurch nicht aktiv.
- Eine gesperrte Kopie hat den Zustand `gesperrt`, damit auch ihr Nextcloud-Konto gesperrt wird. Das
  PDH merkt sich, dass sie eine Kopie war. Nach dem Aufheben ist sie wieder `kopie`, nie `aktiv`, und
  das PDH gibt das Nextcloud-Konto einmal ausdrücklich frei, denn der Abgleich überspringt Kopien.
- `rolle` und `gruppen` nur mit Werten aus `/stand`. Eine geschützte Rolle: 403.
- Das Konto (`konto`) lässt sich nicht ändern.

### PUT und DELETE /benutzer/{id}/verknuepfung

`PUT {"kennung"}` verknüpft ein vorhandenes Konto, `DELETE` löst die Verknüpfung. Ist eine der beiden
Seiten schon anders verknüpft: 409.

### Für alle schreibenden Adressen

- **Geschützte Benutzer lehnt das PDH immer ab (403)**, auch beim Verknüpfen. Ihr Konto verbinden
  sie selbst unter „Mein Konto“, wenn die Anmeldung über domainctl kommt.
- Auf dem Spiegel: 503.
- Jede Änderung steht im Protokoll des PDH, als Urheber „domainctl“, mit altem und neuem Wert.
- Danach läuft der Nextcloud-Abgleich wie bei einer Änderung von Hand.
- Fehler immer als `{"fehler": "kurzer deutscher Satz", "feld": "mail"}`.

Mehr braucht domainctl für den ersten Teil nicht.

## Paket 4: Warnung und Störung bei einem Ausfall (danach)

- domainctl bietet auf jedem Gerät `GET https://<gerät>:8080/pdh/lebt` an, mit demselben Schlüssel.
  Antwort: `{"geraet":"…","hauptgeraet":true,"anmeldung":true}`. Das kommt mit dem Anmeldedienst.
- Das PDH fragt jede Minute alle eingetragenen Geräte. Nach fünf Minuten ohne Antwort: Warnung und
  **genau eine** Störung. Sie nennt, ob das Hauptgerät fehlt oder beide.
- Solange sie offen ist, kommt keine zweite dazu, auch nicht vom Spiegel. Ist domainctl wieder da,
  vermerkt das PDH Uhrzeit und Dauer. Geschlossen wird sie von Hand.
- Übernommen wird nur per Knopf, durch das lokale Notfall-Konto. „Kennwort bei Ausfall des
  Anbieters öffnen“ (`sso_only.go`) bleibt dafür aus.

## Paket 5: Anmeldung und Reservepasswort (danach)

- Anmelden geht über das vorhandene OpenID Connect im PDH, mit domainctl als Anbieter. `sub` ist
  dieselbe Kennung wie oben.
- `PUT /benutzer/{id}/pruefwert {"bcrypt":"…"}` und `DELETE` dazu. Der Wert gilt nur, solange die
  Übernahme per Knopf läuft. Beim Sperren und beim Lösen der Verknüpfung löscht das PDH ihn sofort.

Diese beiden Pakete werden genauer beschrieben, wenn domainctl so weit ist.

## Tests, die das PDH haben sollte

1. Falscher, alter und fehlender Schlüssel; Abgleich aus; der Schlüssel an anderen Adressen.
2. Geschützter Benutzer: ändern, sperren, verknüpfen, geschützte Rolle vergeben. Alles 403.
3. Kopie: keine Anmeldung auf keinem Weg (Passwort, Karte, SSO, App, Terminal), Nextcloud-Konto
   und seine Gruppen bleiben unberührt. Kopie sperren und wieder aufheben: danach wieder Kopie.
4. `If-Match` veraltet: 412, nichts geändert.
5. Sperren beendet eine offene Sitzung.
6. Spiegel: lesen ja, schreiben 503.
7. Anfrage aus dem Internet bzw. über den Cloudflare-Tunnel mit richtigem Schlüssel: 404. Aus dem eigenen Netz und
   über Tailscale: erlaubt.
8. Rolle mit Recht zu Datensicherung oder Core-Einstellungen: geschützt, Vergabe und Änderung 403.
