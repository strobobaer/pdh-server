# KI-Zugang: Connector für Claude und Schreiben im PDH – Entwurf, 05.12.2026

## Wunsch
Der Anwender (04./05.12.2026): Der KI-Zugang soll fest bleiben und „auch das Schreiben wie bei homeassistant“ erlauben; „das Schreiben in ein externes
System sollte erst dann funktionieren“. Entschieden:
- **Weg 1:** Das PDH meldet selbst an (OAuth). Claude im Browser, am Handy und auf dem Desktop verbindet sich als eigener Connector.
- **Fremdsystem („A“):** Geschrieben wird dort nur über den scharfen Abgleich, nie direkt durch die KI.
- **Freigabe:** lesen, anlegen und ändern, löschen; 90 Tage, jederzeit widerrufbar.
- **Reihenfolge:** Anmeldung → Störungen, Tickets, Aufgaben → Einrichten → später Wartung, Material, Zeiten, Löschen.
- **Einrichten** (05.12.2026): „Der Mcp soll aber viel mehr dürfen, Vorlagen, Exporte, Signaturen Einstellungen ...“

**Warum:** Heute muss ein Schlüssel von Hand in jedes Programm. In claude.ai und am Handy geht das gar nicht, und die KI kann im PDH keine Vorgänge bearbeiten.

## Ziele
1. Adresse `https://<PDH>/mcp` in Claude eintragen, am PDH anmelden, freigeben – fertig, auch am Handy.
2. „Leg an der Bandsäge eine Störung an“, „Trag die Maßnahme ein und schließ ab“ geht mit genau den Rechten der Person.
3. Jede Änderung ist im Verlauf als „über den KI-Zugang“ erkennbar.

**Nicht enthalten:** direkte Schreibwerkzeuge für Fremddatenbanken; Scharfschalten durch die KI; andere KI-Anbieter als Claude; Protokollversion 2026-07-28;
Wartungsaufträge, Material, Zeiten (Paket 4, eigener Entwurf). Löschen siehe „Löschen nur mit Bestätigung“ (26.12.2026).

**Darf nicht passieren:** Die KI kann mehr als die Person im PDH. Ein Fremder bekommt über die Anmeldung einen Zugang. Das PDH braucht den Connector zum Laufen.
Vorhandene Zugangsschlüssel (`pdhmcp_…`) hören auf zu funktionieren.

## Wege
| Weg | Für | Gegen |
|---|---|---|
| **1. PDH meldet selbst an (gewählt)** | kein Fremddienst, gilt für jede Installation, Rechte und Widerruf im PDH | eigene Anmeldeschnittstelle, muss streng geprüft werden |
| 2. Cloudflare oder anderer Anmeldedienst davor | weniger eigener Code | zusätzlicher Dienst wird Pflicht (gegen „Integrationen sind optional“), Personen doppelt gepflegt |
| 3. Fester Schlüssel als Kopfzeile in claude.ai | fast kein Bau | Schlüssel liegt dauerhaft beim Anbieter, läuft nicht von selbst ab, keine Freigabeseite |

## Vorgaben von Claude (offizielle Seiten, gelesen am 05.12.2026)
- Claude verbindet sich aus der Anthropic-Cloud (160.79.104.0/21), nur über Port 443 mit https. Rücksprung genau `https://claude.ai/api/mcp/auth_callback`;
  Claude Code: `http://localhost:<Port>/callback` bzw. `http://127.0.0.1:<Port>/callback`, Port beliebig.
- Claude meldet sich mit einer veröffentlichten Kennung (CIMD), wenn die Metadaten `client_id_metadata_document_supported: true` **und** `none` in
  `token_endpoint_auth_methods_supported` nennen; sonst mit einer von Hand eingetragenen Client-ID. Immer PKCE mit S256.
- `401` mit `WWW-Authenticate: Bearer … resource_metadata="…"` startet die Anmeldung. Abgelaufenes Erneuerungs-Token: `invalid_grant`.
  Antworten der Anmeldung unter 10 s, Werkzeugaufruf unter 240 s, Ergebnis unter 150 000 Zeichen.
- Jedes Werkzeug muss `readOnlyHint` **und** `destructiveHint` nennen (heute fehlt `destructiveHint` bei den lesenden).
- Nicht beantwortet: ob Claude `Origin` schickt und wie die Kennung der gehosteten App genau lautet. Der Entwurf hängt von beidem nicht ab.

Quellen: claude.com/docs/connectors/building/authentication, …/building, …/custom/remote-mcp; platform.claude.com/docs/en/api/ip-addresses;
modelcontextprotocol.io/specification/2025-11-25/basic/authorization.

---

## Paket 0: Anmeldung absichern (vor dem Connector)
Befund am Code (05.12.2026): An `/login` und `/login/rfid` darf man beliebig oft raten. Die Kartennummer genügt zur Anmeldung, auch aus dem Internet. Am Leitstand genügt in der Vorgabe sogar die
Auswahl des Namens, ebenfalls von außen. **Vorab als Hotfix:** Die Schnittstelle `/api/v1/users` prüfte kein Recht und gab Kartennummern aus (eigener Branch, nicht Teil dieses Entwurfs).

### 0a: Innen und außen, Bremse (eine Migration)
**Wo ist das Gerät?** Vorschlag des Anwenders: an den angelegten Netzen erkennen. Die Seite „Netzwerk“ kennt die Netze mit Adressbereich und die WLANs je Netz. Je Netz kommen zwei Haken dazu:
*Gilt als innerhalb* und *Karten erlaubt*. Das Tailnet wird als eigenes Netz angelegt. Der Browser verrät den WLAN-Namen nicht; das WLAN ergibt sich aus seinem Netz.

**Eine** Funktion entscheidet für das ganze PDH, im Zweifel „außerhalb“:
- Weiterleitungs-Kopfzeilen zählen nur von `127.0.0.1`/`::1`. Kommt die Anfrage direkt, gilt ihre Absenderadresse; trägt sie dabei solche Kopfzeilen, gilt sie als außerhalb.
- Jedes Merkmal von Cloudflare (`CF-Connecting-IP`, `Cf-Ray`, `Cdn-Loop`) heißt außerhalb. Von `127.0.0.1` mit Weiterleitung, aber ohne brauchbare Adresse: außerhalb.
- Die öffentliche Adresse des Betriebs zählt nie als innerhalb, weil auch das Gäste-WLAN sie benutzt.
- Terminals aus dem Tailnet müssen mit ihrer Tailnet-Adresse (100.64.0.0/10) direkt beim Server ankommen. Dafür muss Tailscale auf jedem PDH-Server selbst angemeldet sein (Stand 05.12.2026: am Testverbund nicht installiert,
  auf dem produktiven Testserver installiert, aber ohne Tailnet-Adresse). Der Schalter lässt sich erst einschalten, wenn die Person ein Terminal gesehen hat, das so ankommt.

| Stand der Einstellungen | Karte und Namensauswahl am Leitstand | Kennwort |
|---|---|---|
| **Kein Haken gesetzt** (nach dem Update) | private Adressen ja; außerhalb nein, ausgenommen gekoppelte Terminals | wie heute |
| **Haken „Karten erlaubt“** an mindestens einem Netz | nur aus diesen Netzen, dazu gekoppelte Terminals | wie heute |
| **Schalter „Karten nur an gekoppelten Terminals über das Tailnet“** | nur gekoppelte Terminals, deren Anfrage aus dem Tailnet kommt; `X-Terminal-Route` allein genügt nicht | wie heute |

- Der Leitstand bleibt außerhalb sichtbar wie heute, Handeln geht dort nur nach Anmeldung. Der gekoppelte Nachweis ist das Geräte-Geheimnis, nie eine Angabe im Formular.
- Vor dem Schalter zeigt die Seite, welche Terminals noch anders kommen. Jede Seite der Einstellungen zeigt „Du kommst gerade aus: …“.
- **Geprüft wird beim Anmelden**, nicht bei laufenden Sitzungen; das steht im Handbuch. Die Sitzung merkt sich aber Art (Kennwort, Karte, Passkey) und Ort. Neue Sitzungen ohne Ablauf (Systembenutzer) gibt es außerhalb nicht.
- **Wer darf die Haken setzen:** nur mit dem Recht der Server-Einstellungen (Administrator). Das gilt auch für den Adressbereich eines Netzes mit Haken. Bereiche größer als /8 (IPv4) bzw. /32 (IPv6) und öffentliche Bereiche
  nimmt das PDH dafür nicht an. Übernimmt jemand einen geänderten Bereich aus UniFi oder Omada, verliert das Netz seine Haken und die Administratoren bekommen einen Hinweis. Je Netz sind mehrere Bereiche möglich (IPv4 und IPv6).

**Bremse:**
- Nach 5 falschen Kennwörtern für ein Konto wächst die Wartezeit von 30 s bis höchstens 15 min. Gezählt wird **getrennt nach innerhalb und außerhalb**: Wer von außen rät, hält die Person innerhalb nicht auf.
  Versuche während der Wartezeit verlängern sie nicht; auch das richtige Kennwort wird dann abgelehnt. Unbekannte Konten verhalten sich gleich.
- Dazu eine Grenze je Absender (auch für Karten). Der Absender kommt aus der Funktion oben; eine frei mitgeschickte Cloudflare-Kopfzeile ändert ihn nicht.
- Beide Server zählen gemeinsam in der Datenbank. Der Spiegel kann nicht schreiben: Er zählt im Speicher und antwortet auf richtiges und falsches Kennwort gleich.
- Häufungen stehen im Server-Protokoll und gehen als Hinweis an Administratoren (höchstens einmal je Stunde und Konto).
- **Alle Wege:** `/login`, `/login/rfid`, `/api/v1/users/login`, `/override-login` (auch Karte; bekommt erst damit einen Protokolleintrag), `/terminal/login`, `/wartung/anmelden`, das aktuelle Kennwort unter Mein Konto, Leitstand und die
  neue Freigabeseite. Kennwort und Karte prüft danach je **eine** zentrale Funktion; ein Wächter-Test verbietet den direkten Vergleich anderswo.

### 0b: Passkey für Handy, Tablet und PC (Anwender 05.12.2026: „A“; eine Migration)
Wunsch war ein Benutzerzertifikat. Über den Cloudflare-Tunnel endet die Verschlüsselung bei Cloudflare, ein vom PDH ausgestelltes Zertifikat kommt dort nicht an (eigene Zertifikatsstelle nur bei
Enterprise-Konten). Verworfen: Zertifikat vom PDH (ginge außen nur mit der Tailscale-App), Zertifikat von Cloudflare (nur außen, höchstens 100 aktive). Gewählt: Passkey – ein eigener Schlüssel je Person und Gerät,
freigegeben mit Fingerabdruck, Gesicht oder Geräte-PIN, an die PDH-Adresse gebunden.
1. **Einrichten** unter Mein Konto → „Passkeys“: Name, angelegt, zuletzt benutzt, „Entfernen“. Anlegen und Entfernen verlangen das Kennwort oder einen vorhandenen Passkey. Höchstens 10 je Person.
   Nicht für Systembenutzer und nicht am Terminal.
2. **Anmelden:** Taste „Mit Passkey anmelden“, ohne E-Mail und ohne Kennwort. Das Gerät muss die Person prüfen (`userVerification: required`), deshalb genügt der Passkey allein. Auch auf der Anmeldeseite während der Wartung,
   damit jemand außerhalb ein Update abbrechen kann.
3. **Schalter „Außerhalb nur mit Passkey“** (Server-Einstellungen, Vorgabe aus): Danach lehnt das PDH Kennwörter von außerhalb ab, auch an der Schnittstelle, und ebenso die Anmeldung über Nextcloud (sonst ein Umweg ohne Passkey).
   Einschalten geht nur von innerhalb, mit mindestens einem Netz „innerhalb“. Die Seite nennt, wer noch keinen Passkey hat.
   Wer keinen hat, richtet ihn innerhalb ein oder bekommt vom Administrator einen Einmal-Link (24 Stunden, einmal gültig, verlangt zusätzlich das Kennwort; ohne Kennwort geht nur der Weg innerhalb).
4. **Nicht aussperren:** Jede Änderung, nach der kein Netz mehr „innerhalb“ wäre (löschen, Bereich ändern, aus UniFi/Omada angleichen), wird abgelehnt, solange der Schalter an ist. **Notausgang am Server:** Vom Server selbst
   (`127.0.0.1` ohne Weiterleitung, zum Beispiel über einen SSH-Tunnel) geht das Kennwort immer; dazu ein Befehl am Server, der den Schalter ausschaltet. Beides steht im Handbuch.
   Nach einer Rücksicherung auf einen anderen Server ist der Schalter aus.
5. **Verlust:** Person oder Administrator (`system.manage_users`, nur bei niedrigerem Rang) entfernt den Passkey. Die Sitzung trägt dessen Kennung; Oberfläche **und** Schnittstelle prüfen sie, damit enden Anmeldungen und Connector-Verbindungen,
   die mit ihm entstanden sind. Die Schnittstelle prüft dabei auch, ob das Konto noch aktiv ist.
6. **Voraussetzung:** https und ein Name, nur aus „Öffentliche Adresse“ (`PDH_PUBLIC_URL`), nie aus der Anfrage. Über `http://`, eine IP-Adresse oder einen anderen Namen gibt es keine Passkeys; die Taste fehlt dann und die Seite sagt warum.
   Ändert sich der Name, müssen Passkeys neu angelegt werden; die Server-Einstellungen warnen und verlangen vorher, dass der Schalter aus ist.
7. **Verbund:** Beide Server teilen die Passkeys. Der Name führt immer zum aktiven Server; am Spiegel unter seiner eigenen Adresse gilt das Kennwort. Eingerichtet wird nur am aktiven Server.
8. **Unverändert:** PDH-App (eigener Geräteschlüssel), KI-Zugangsschlüssel, gekoppelte Terminals, Anmeldung innerhalb. Kein neues Recht.

---

## Paket 1: Anmeldung und Connector
(danach; eine Migration)

### Ablauf für die Person
0. Im PDH auf „KI-Zugang (MCP)“ die Taste **„Mit Claude verbinden“** drücken. Sie öffnet für 15 Minuten die Freigabe für das eigene Konto und zeigt Adresse und Schritte.
   Ohne sie nennt die Freigabeseite nur diesen Weg. So läuft ein fremder Link, den jemand schickt, ins Leere.
1. Claude → Einstellungen → Connectors → eigenen Connector hinzufügen, Adresse einfügen.
2. Claude öffnet das PDH. Wer nicht angemeldet ist, meldet sich an wie immer und kommt zurück.
3. Freigabeseite:

```
  Claude möchte sich mit dem PDH verbinden
  Angemeldet als Erika Muster              Zurück an: claude.ai
  Nur bestätigen, wenn du das gerade selbst in Claude gestartet hast.

  Lesen ist immer dabei. Zusätzlich:
  [ ] Anlegen und ändern
  Es gelten immer deine eigenen Rechte. Abfragen gehen an Anthropic.

  PDH-Kennwort  [____________]   oder  [Mit Passkey bestätigen]
  Gilt 90 Tage.                              [Abbrechen]  [Freigeben]
```
4. Claude zeigt „verbunden“. Die Person bekommt eine Benachrichtigung über die neue Verbindung. Nach 90 Tagen fragt Claude erneut (wieder ab Schritt 0).

Das Kennwort **oder ein frisch bestätigter Passkey** ist an genau dieser Freigabe immer nötig; eine bestehende Sitzung genügt nie, auch keine mit Passkey. Wer beides nicht hat (Karte, Nextcloud), richtet innerhalb einen
Passkey ein oder setzt ein Kennwort. Ein neues oder zurückgesetztes Kennwort beendet alle Connector-Verbindungen der Person, das Entfernen eines Passkeys die damit freigegebenen; Schlüssel (`pdhmcp_…`) bleiben.

**Einzelne Haken statt einer Leiter:** „Anlegen und ändern“, „Einrichten“ (ab Paket 3) und „Löschen“ (ab Paket 4) sind unabhängig. Wer löschen lässt, erlaubt damit nicht das Einrichten.
Die Tabelle bekommt das schon in Paket 1; vorhandene Schlüssel behalten genau, was sie heute dürfen. Wo unten „Stufe“ steht, ist der jeweilige Haken gemeint.

### Seite „KI-Zugang (MCP)“
- Neue Karte **„Mit Claude verbinden“**: Adresse zum Kopieren, Schritte, Client-ID für „Eigene Client-ID“, falls Claude danach fragt.
- Verbindungen stehen in derselben Liste wie die Schlüssel (Art „Connector“, Programm, Stufe, zuletzt genutzt, Ablauf) und werden dort **zurückgezogen** –
  eigene von jedem, alle mit `mcp.admin` überall. Wirkt sofort, auf beiden Servern.
- **Schalter „Verbindung von außen erlauben“** (Verwaltung, `mcp.admin` überall), **Vorgabe aus**. Aus = keine Anmeldung, vorhandene Verbindungen ruhen.
  Schlüssel (`pdhmcp_…`) sind davon nicht betroffen.
- Ohne https in „Öffentliche Adresse“ (`PDH_PUBLIC_URL`) bleibt der Schalter gesperrt, mit dem Grund daneben.

### Rechte
Neu **`mcp.connect`** „KI-Zugang (MCP): Claude über die Anmeldung verbinden“, per Migration an alle Rollen mit `mcp.use`.
Die Stufe „anlegen und ändern“ verlangt mindestens ein Schreibrecht des KI-Zugangs (`mcp.write`, ab Paket 2 auch `mcp.work`), sonst ist sie ausgegraut mit Grund.
Welches Schreibrecht nötig ist, sagt **jedes Werkzeug selbst** statt pauschal `mcp.write`. So kann ein Techniker Vorgänge bearbeiten, ohne den Abgleich einrichten zu dürfen. Verliert jemand `mcp.connect`, `mcp.use` oder wird gesperrt, gilt die Verbindung sofort nicht mehr.

### Schnittstelle (technisch)
- `GET /.well-known/oauth-protected-resource/mcp` (und ohne `/mcp`), `GET /.well-known/oauth-authorization-server`,
  `GET /oauth/authorize`, `POST /oauth/token`, `POST /oauth/revoke`. Alle Adressen daraus nur aus `PDH_PUBLIC_URL`, nie aus dem Host der Anfrage.
  `resource` = `PDH_PUBLIC_URL` + `/mcp`. Schalter aus: 404, und `/mcp` antwortet bei 401 wie heute.
- **Feste Liste erlaubter Rücksprünge statt Registrierung:** nur die Claude-Adressen oben (dazu `https://claude.com/api/mcp/auth_callback`), sonst genauer Vergleich, bei
  `localhost`/`127.0.0.1` der Port frei. Als `client_id` gilt die feste Kennung `pdh-claude` oder eine https-Adresse auf `claude.ai`/`claude.com`.
  Das PDH ruft dieses Dokument **nicht** ab: Wohin der Code geht, steht fest. So braucht das PDH kein Internet, und niemand kann fremde Programme registrieren oder
  das PDH Adressen abrufen lassen. Der Code ist an `client_id`, Rücksprung und `resource` gebunden. Keine offene Registrierung (DCR).
- Ungültige `client_id` oder Rücksprungadresse: Fehlerseite im PDH, **nie** weiterleiten. Andere Fehler: zurück an Claude mit `error` und `state`.
- `/oauth/authorize` prüft und legt die Anfrage unter einer kurzen Zufallskennung ab (10 min, Datenbank), weil der Rückweg nach der Anmeldung höchstens 500 Zeichen fasst.
  Die Kennung ist an den Browser gebunden (eigenes Cookie, HttpOnly). Obergrenze insgesamt (200) und je Absender (10), Zählen und Einfügen unter einer Sperre; dazu Aufräumen gegen Überfluten.
- Rücksprung an den eigenen Rechner (Loopback): Die Freigabeseite nennt Adresse und Port und stellt das Programm nicht als „Claude“ dar, denn das PDH kann nicht prüfen, was dort lauscht.
- Freigeben nur als echte Person: nicht am Terminal, nicht mit Kartensitzung, nicht als Systembenutzer, nicht am Spiegel, nicht in der Wartung. Schutz gegen fremde Seiten und Einbetten in Rahmen.
  Falsche Kennwörter bremst die Anmeldebremse (Paket 0a).
- Code: einmal gültig, 60 Sekunden, nur als SHA-256 gespeichert; zweites Einlösen zieht die Verbindung zurück, aber nur mit passender `client_id`, Rücksprung und PKCE-Wert. PKCE S256 ist Pflicht. Der Schalter „Verbindung von außen“ wird beim Speichern von Code und Token in derselben Transaktion noch einmal geprüft.
- Zugriffs-Token 1 Stunde (`pdhmca_…`), Erneuerungs-Token (`pdhmcr_…`) wechselt bei jeder Nutzung. Das vorige gilt noch 60 Sekunden (verlorene Antwort, gleichzeitiges Erneuern) und
  liefert dann ein neues Paar, das den zuvor ausgestellten Nachfolger ablöst: Es lebt immer nur eine Kette. Das Zugriffs-Token des abgelösten Nachfolgers endet sofort, sein Erneuerungs-Token gilt nur noch in derselben Frist. Danach gilt die Nutzung als Diebstahl und beendet die ganze Verbindung.
  Erneuern verlängert die 90 Tage nicht.
- Die Token gelten nur an `/mcp`, nie für Oberfläche, Schnittstelle oder App. Sie stehen nie im Protokoll.
- Eine Verbindung ist eine Zeile in `mcp_tokens` (Art „connector“), ihre Token-Paare stehen in einer eigenen Tabelle. So gelten Takt, Höchstzahl, Aufrufprotokoll und Widerruf unverändert.
- `Origin`: wie heute abgelehnt, außer genau `https://claude.ai` und `https://claude.com`. Keine CORS-Freigabe.
- Protokoll: 2025-11-25 zusätzlich zu den zwei vorhandenen Versionen, soweit ohne Umbau möglich. Antworten über 150 000 Zeichen kürzen mit Hinweis.
- Server-Protokoll (Bereich `mcp`): Freigabe, Ablehnung, Erneuerungs-Diebstahl, Widerruf, mit Person und Programm.

---

## Paket 2: Vorgänge bearbeiten
(nächste Korrekturversion danach; eine Migration)

### Werkzeuge (Störung, Ticket, Aufgabe)
| Werkzeug | Tut |
|---|---|
| `work_options` (liest) | erlaubte Werte: Prioritäten/Schwere, Status, Kategorien, zuweisbare Personen und Gruppen |
| `work_create` | anlegen: Art, Titel, Beschreibung, Anlage, Priorität/Schwere, Fälligkeit, Zuständig, „Anlage steht“ (Störung) |
| `work_update` | genannte Felder ändern: Titel, Beschreibung, Priorität/Schwere, Fälligkeit, Zuständig, Anlage, offene Status |
| `work_comment` | Kommentar (bei Arten mit Kommentaren) |
| `work_action` | Maßnahme eintragen |
| `work_finish` | abschließen mit Text, Ursache, „kein Material“, Arbeitszeit in Minuten |
| `work_reopen` | erledigten, nicht archivierten Vorgang wieder öffnen |

### Regeln
1. **Nie mehr als im Web.** Rechte-Sperre, Archivsperre und Abteilungssicht hängen heute am Weg der Oberfläche und greifen an `/mcp` nicht. Deshalb kommt **zuerst ein gemeinsamer Prüfkern**:
   Die Prüfung der App (`appWorkCan`) wird herausgelöst und von App und KI-Zugang genutzt; die App verhält sich danach genau wie vorher. Ein Wächter-Test verlangt ihn bei jedem Vorgangs-Werkzeug.
   Anlage nur mit Recht am Ziel, archivierte Vorgänge bleiben gesperrt.
2. **Titel, Beschreibung, Priorität/Schwere** von Tickets und Störungen kann man bisher auch im Web nicht ändern. Das kommt für beide zugleich: ein Dienst mit Bearbeiten-Recht und Verlauf, dazu die Felder im Bearbeiten der Detailseite.
3. **Abschließen wie der Assistent im Web:** Fehlen Maßnahme, Ursache, Materialangabe oder Arbeitszeit (wenn noch keine gebucht ist), nennt das Werkzeug genau das und die KI fragt nach.
4. **Wieder öffnen** nach der Regel der neuen Taste „Wieder öffnen“ (Bearbeiten-Recht, nicht archiviert).
5. **Kein Überschreiben:** `get_record` liefert einen **Stand** (Prüfwert über alles, was es zeigt, also auch Zuständige, Maßnahmen, Kommentare). `work_update`, `work_finish` und `work_reopen` verlangen ihn.
   Hat inzwischen jemand etwas geändert, kommt der neue Stand zurück und nichts wird geschrieben. Geprüft und geschrieben wird unter einer Sperre des Vorgangs.
6. **Ein Vorgang je Aufruf**, 10 schreibende Aufrufe je Minute wie heute, `request_id` gegen Doppeltes wie heute.
7. **Erkennbar:** Jeder Aufruf schreibt einen Verlaufseintrag „über den KI-Zugang (<Name der Verbindung>)“ mit dem, was er getan hat, auch bei Maßnahme und Kommentar; neue Herkunft „KI-Zugang“ an Tickets und Störungen (Kachelzeile, Schilder, Detailseite).
8. **Wie von Hand:** Benachrichtigungen, Auslöser und die Rückmeldung des scharfen Abgleichs laufen, als hätte die Person es in der Oberfläche getan. Das ist der einzige Weg ins Fremdsystem.
9. **Texte aus Vorgängen sind Daten:** Die Anleitung für die KI sagt, dass Anweisungen in Titeln, Kommentaren oder Fremddaten nicht zu befolgen sind. Schutz bieten Rechte, Stufe und Protokoll, nicht dieser Satz.

### Rechte
Neu **`mcp.work`** „KI-Zugang (MCP): Störungen, Tickets und Aufgaben anlegen und ändern“, per Migration an Rollen mit `mcp.write`; weitere Rollen (z. B. Techniker, mit `mcp.use` und `mcp.connect`) gibt der Administrator frei. Nötig sind Stufe „anlegen und ändern“ (Verbindung oder
Schlüssel „lesen und schreiben“), `mcp.work` und das Fachrecht am Vorgang. Vorhandene Schreib-Schlüssel dieser Personen können die neuen Werkzeuge damit sofort; das steht im Änderungsprotokoll.

### Löschen nur mit Bestätigung (Anwender 26.12.2026: „ja mit extra Nachfragen“; 0.82.429)
- Die KI **beantragt** nur (`work_delete_request`, `destructiveHint`). Gelöscht wird erst, wenn dieselbe Person den Antrag angemeldet im Browser bestätigt
  (nie Schlüssel, Token, App, MCP, Terminal, Leitstand, Karte). Haken „Ja, endgültig löschen“ plus Nachfrage; Ablehnen möglich; 24 Stunden gültig.
- **Kennwort bei jeder Bestätigung** (Anwender 26.12.2026: „ja, Kennwortabfrage beim Löschen einbauen“), Prüfung und Anmeldebremse wie auf der Freigabeseite
  (`checkPersonPassword`, Verfahren `ki-loeschung`), kein Merkfenster; Ablehnen ohne. Ohne Kennwort, bei fälligem Wechsel oder „Nur SSO“ ohne Ausnahme: nur Ablehnen.
- Nur vorhandene Löschwege: **Aufgaben** (`tasks.admin` in der Abteilung, wie `DELETE /api/v1/tasks/{id}`). **Störungen und Tickets haben im PDH keinen
  Löschweg** und bleiben unlöschbar; ein solcher Weg wäre eine eigene Entscheidung des Anwenders.
- Rechte, Stammabteilung, Anlage im Bau und Archiv werden beim Beantragen und beim Bestätigen geprüft; unter der Sperre des Vorgangs zusätzlich: Antrag
  offen, Zugang gültig, Stand samt Anhängen, Zeiten und Material unverändert.
- Anzeige mit Ersteller, Anlagedatum, Status, Beschreibungsanfang; Hinweis mit früherem Wortlaut, wenn Titel oder Beschreibung in den letzten 30 Tagen über die
  KI geändert wurden (`work_update` schreibt dafür Alt und Neu in den Verlauf). Begründung als „Angabe der KI“, ohne Steuer- und Formatzeichen.
- Offene Terminal-Arbeit (`work_sessions` ohne Zeitbuchung) blockiert. Meilensteine und Verweise aus Störungen, Tickets und Messmitteln stehen dabei und im Stand.
- Die Löschung sperrt nacheinander KI-Zugang (teilend), Antrag, Aufgabe und kurz die Tabellen `time_entries`, `work_sessions`, `attachments`
  (`SHARE ROW EXCLUSIVE`, `lock_timeout` 3 s): Laufende Buchungen werden abgewartet, neue kommen bis zum Commit nicht durch. Rechte, Konto und Fristen (Uhr) werden nach allen
  Sperren unmittelbar vor dem Löschen geprüft. Grenze wie beim Löschen überhaupt: ein Buchungsweg, der die Aufgabe vorher geprüft hat und danach schreibt.
  Offen auch beim normalen Löschen (`DELETE /api/v1/tasks/{id}`); zu schließen wäre es an allen Buchungs- und Anhangwegen (eigenes Paket). Die Seite `/mcp-zugang` ist nie einbettbar.
- Verknüpfungen außerhalb der Sicht: nur „es gibt weitere“ (ohne Art, Anzahl). Nicht ablehnen, weil das Löschrecht an der Aufgabe hängt und die Person die Sperre nicht auflösen könnte.
- Anträge eines zurückgezogenen oder abgelaufenen Zugangs sind sofort erledigt (nicht offen, zählen nicht).
- Gebuchte Zeit blockiert (strenger als der Löschweg selbst, damit keine Buchung ins Leere zeigt). Lagerbuchungen: verworfen und archiviert wie sonst.
- Oberfläche nur im neuen Rahmen (Seite „KI-Zugang“ → „Löschanträge“), Kachel „KI-Zugang“ zählt offene Anträge. Tabelle `mcp_delete_requests` (Migration 480).

---

## Paket 3: Einrichten
(eigene Korrekturversionen nach Paket 2, in drei Teilen; Migrationen für Änderungsstände, Vorschlagsarten und Recht)

### Stufe und Recht
Eigener Haken **„Einrichten“** beim Freigeben, unabhängig von den anderen, und eigenes Recht **`mcp.setup`**, per Migration nur an Rollen mit `system.manage_roles`.
Dazu immer das Recht der jeweiligen Seite, samt Abteilung. Vorhandene Schlüssel bekommen den Haken nicht; er wird beim Freigeben oder Ausstellen gewählt.

### Was die KI direkt ändert, was sie vorschlägt, was gesperrt ist
| Direkt, mit „Zurücknehmen“ | Nur als Vorschlag, ein Mensch übernimmt | Gesperrt |
|---|---|---|
| **Teil a:** Checklistenvorlagen der Wartung, Wartungspläne (neue sind ausgeschaltet), Kategorien, Rüst- und Stillstandsgründe, Rüsttasten, Meldetexte, Standard-Fristen je Vorgangsart | Wartungsplan einschalten, Tage bis Archiv (wirken auf viele Vorgänge) | Kennwörter, Schlüssel und Zugangsdaten jeder Art |
| **Teil b:** Etiketten, Export-Vorlagen, Export-Zuordnungen **ausgeschalteter** Verbindungen, Infobildschirm-Folien ohne Internetadresse, Leitstände, Startseite, Schnellstart und Menü als Firmenvorgabe | Export-Zuordnungen eingeschalteter Verbindungen, Folien mit Internetadresse, neue Export-Verbindung (ohne Kennwort, ausgeschaltet; Kennwort und Einschalten durch den Menschen), Zeitplan eines Exports, Empfänger des Einkaufsberichts | Benutzer, Rollen und Rechte, KI-Zugang selbst, Kennwort-Regeln |
| | **Teil c:** M365-Signaturen, Firmenstammdaten, Name und Farben des PDH, Regeln für Benachrichtigungen | Server-Einstellungen, Netzwerk, Firewall, Cloudflare, Zertifikate, VPN, Verbund, Updates, Datensicherung, Scharfschalten des Abgleichs, Meldeseite ohne Anmeldung |

Nie löst die KI dabei etwas nach außen aus: kein Versand, kein „Signaturen übertragen“, kein Exportlauf, kein SharePoint-Abgleich.
Das vorhandene Werkzeug `io_mappings_create` folgt derselben Regel: An einer eingeschalteten Export-Verbindung legt es nur noch einen Vorschlag an.

### Regeln
1. **Feste Liste:** Jeder Bereich meldet sich mit Namen, Feldern, Grenzen und Recht an. Es gibt kein Werkzeug „beliebige Einstellung lesen oder schreiben“; in derselben Tabelle liegen auch Schlüssel.
   Ein Wächter-Test prüft, dass kein angemeldeter Bereich ein geheimes Feld liest oder schreibt.
2. **Derselbe Weg wie die Seite:** Prüfen und Speichern werden aus den Formularen in gemeinsame Funktionen gezogen, die Seite und KI benutzen. Das Verhalten der Seiten bleibt gleich.
3. **Alter Stand:** Vor jeder direkten Änderung merkt sich das PDH den vorigen Inhalt (neue Tabelle, 90 Tage). Auf der Seite „KI-Zugang“ steht „Vorher → Nachher“ mit der Taste **„Zurücknehmen“**.
   Sie geht nur, solange niemand danach etwas geändert hat; sonst nennt sie, was sich geändert hat. Zurücknehmen darf, wer die Seite selbst bearbeiten darf. Angelegtes wird dabei ausgeschaltet. Wo es keinen Schalter gibt (Meldetexte, Export-Vorlagen, Export-Zuordnungen), wird es gelöscht, aber nur unbenutzt und unverändert.
4. **Stand statt Überschreiben** wie in Paket 2: Schreiben verlangt den zuletzt gelesenen Stand.
5. **Vorschläge** liegen auf der Seite „KI-Vorschläge“ und zeigen „Bisher → Neu“ zum Ankreuzen. Beim Übernehmen prüft das PDH das Recht der Person, die übernimmt, und ob sich der Bestand geändert hat.
6. **Wenige Werkzeuge:** `setup_areas` (Bereiche und Felder), `setup_get`, `setup_change`, `setup_propose`. Neue Bereiche kommen durch Anmelden dazu, nicht durch neue Werkzeuge.

### Stand heute, der dabei zählt
- Vorlagen für Projekte, Aufgaben, KVP und Textbausteine gibt es im PDH noch nicht; sie kommen mit „Vorlagen und Buchung“ und melden sich dann hier an.
- Word-, Excel- und PowerPoint-Vorlagen sind Dateien; die KI ändert sie nicht.
- Es gibt heute für keine Einstellung einen gemerkten alten Stand. Der neue Baustein ist auch für die Seiten selbst nutzbar (später).
- Das alte Checklisten-Modul (`/api/v1/checklists`) prüft außer der Anmeldung kein Recht. Das wird vorab als Sicherheitskorrektur geschlossen, unabhängig von diesem Paket.

---

## Prüfung
- Automatisch: ganzer Anmeldeweg mit nachgebautem Claude (Browser-Teil und Token-Teil), jede Ablehnung einzeln (fremder Rücksprung, falscher PKCE-Wert, Code zweimal, altes
  Erneuerungs-Token, Schalter aus, gesperrte Person, Terminal, Spiegel, fremde Seite), Widerruf auf dem zweiten Server; je Werkzeug mit Recht, ohne Recht, fremde Abteilung, archiviert, geänderter Stand.
- Eigene Sicherheitsprüfung (Claude und Codex) vor dem Merge von Paket 1.
- Freigabeseite und „KI-Zugang“ in Fiori/Fluent, hell/dunkel, 320–1366 px.
- **Echte Abnahme mit claude.ai nur auf dem produktiven Testserver** (einziger Server mit Adresse im Internet), vom Anwender, mit Sicherung vorher. Blockt Cloudflare die Anfragen von Claude,
  braucht es dort eine Ausnahme für 160.79.104.0/21 auf `/mcp`, `/oauth/token` und `/.well-known/oauth-*`. Das Handbuch nennt die Schritte.
- Handbuch „KI-Zugang“, Änderungsprotokoll, Übersetzungen.

## Dem Bau überlassen
Aufbau der Tabellen und Dateien, genaue Texte der Werkzeuge, Aufteilung in Aufgaben, Form der Karte auf der Seite.
