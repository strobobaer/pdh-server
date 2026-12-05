# KI-Zugang: Connector für Claude und Schreiben im PDH – Entwurf, 05.12.2026

## Wunsch
Der Anwender (04./05.12.2026): Der KI-Zugang soll fest bleiben und „auch das Schreiben wie bei homeassistant“ erlauben; „das Schreiben in ein externes
System sollte erst dann funktionieren“. Entschieden:
- **Weg 1:** Das PDH meldet selbst an (OAuth). Claude im Browser, am Handy und auf dem Desktop verbindet sich als eigener Connector.
- **Fremdsystem („A“):** Geschrieben wird dort nur über den scharfen Abgleich, nie direkt durch die KI.
- **Freigabe:** lesen, anlegen und ändern, löschen; 90 Tage, jederzeit widerrufbar.
- **Reihenfolge:** Anmeldung → Störungen, Tickets, Aufgaben → später Wartung, Material, Zeiten, Löschen.

**Warum:** Heute muss ein Schlüssel von Hand in jedes Programm. In claude.ai und am Handy geht das gar nicht, und die KI kann im PDH keine Vorgänge bearbeiten.

## Ziele
1. Adresse `https://<PDH>/mcp` in Claude eintragen, am PDH anmelden, freigeben – fertig, auch am Handy.
2. „Leg an der Bandsäge eine Störung an“, „Trag die Maßnahme ein und schließ ab“ geht mit genau den Rechten der Person.
3. Jede Änderung ist im Verlauf als „über den KI-Zugang“ erkennbar.

**Nicht enthalten:** direkte Schreibwerkzeuge für Fremddatenbanken; Scharfschalten durch die KI; andere KI-Anbieter als Claude; Protokollversion 2026-07-28;
Wartung, Material, Zeiten, Löschen (Paket 3, eigener Entwurf).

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

## Paket 1: Anmeldung und Connector
(nächste freie Korrekturversion nach der Rückmeldung; eine Migration)

### Ablauf für die Person
1. Claude → Einstellungen → Connectors → eigenen Connector hinzufügen, Adresse von der Seite „KI-Zugang (MCP)“ einfügen.
2. Claude öffnet das PDH. Wer nicht angemeldet ist, meldet sich an wie immer und kommt zurück.
3. Freigabeseite:

```
  Claude möchte sich mit dem PDH verbinden
  Angemeldet als Erika Muster              Zurück an: claude.ai
  Nur bestätigen, wenn du das gerade selbst in Claude gestartet hast.

  (•) Nur lesen
  ( ) Lesen, anlegen und ändern
  Es gelten immer deine eigenen Rechte. Abfragen gehen an Anthropic.

  Kennwort  [____________]      (nur, wenn die Anmeldung älter als 10 Minuten ist)
  Gilt 90 Tage.                              [Abbrechen]  [Freigeben]
```
4. Claude zeigt „verbunden“. Nach 90 Tagen fragt Claude erneut.

„Löschen“ erscheint als dritte Stufe erst mit Paket 3, wenn es solche Werkzeuge gibt.

### Seite „KI-Zugang (MCP)“
- Neue Karte **„Mit Claude verbinden“**: Adresse zum Kopieren, Schritte, Client-ID für „Eigene Client-ID“, falls Claude danach fragt.
- Verbindungen stehen in derselben Liste wie die Schlüssel (Art „Connector“, Programm, Stufe, zuletzt genutzt, Ablauf) und werden dort **zurückgezogen** –
  eigene von jedem, alle mit `mcp.admin` überall. Wirkt sofort, auf beiden Servern.
- **Schalter „Verbindung von außen erlauben“** (Verwaltung, `mcp.admin` überall), **Vorgabe aus**. Aus = keine Anmeldung, vorhandene Verbindungen ruhen.
  Schlüssel (`pdhmcp_…`) sind davon nicht betroffen.
- Ohne https in „Öffentliche Adresse“ (`PDH_PUBLIC_URL`) bleibt der Schalter gesperrt, mit dem Grund daneben.

### Rechte
Neu **`mcp.connect`** „KI-Zugang (MCP): Claude über die Anmeldung verbinden“, per Migration an alle Rollen mit `mcp.use`.
Die Stufe „anlegen und ändern“ verlangt `mcp.write`, sonst ist sie ausgegraut mit Grund. Verliert jemand `mcp.connect`, `mcp.use` oder wird gesperrt, gilt die Verbindung sofort nicht mehr.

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
  Die Kennung ist an den Browser gebunden (eigenes Cookie, HttpOnly). Obergrenze und Aufräumen gegen Überfluten.
- Freigeben nur als echte Person: nicht am Terminal, nicht mit Kartensitzung, nicht als Systembenutzer, nicht am Spiegel, nicht in der Wartung. Schutz gegen fremde Seiten und Einbetten in Rahmen.
  Falsches Kennwort zählt wie eine falsche Anmeldung.
- Code: einmal gültig, 60 Sekunden, nur als SHA-256 gespeichert; zweites Einlösen zieht die Verbindung zurück. PKCE S256 ist Pflicht.
- Zugriffs-Token 1 Stunde (`pdhmca_…`), Erneuerungs-Token (`pdhmcr_…`) wechselt bei jeder Nutzung. Das vorige gilt noch 60 Sekunden (verlorene Antwort);
  danach gilt seine Nutzung als Diebstahl und beendet die Verbindung. Erneuern verlängert die 90 Tage nicht.
- Die Token gelten nur an `/mcp`, nie für Oberfläche, Schnittstelle oder App. Sie stehen nie im Protokoll.
- Eine Verbindung ist eine Zeile in `mcp_tokens` (Art „connector“). So gelten Takt, Höchstzahl, Aufrufprotokoll und Widerruf unverändert.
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
| `work_update` | genannte Felder ändern, auch Zuständig, Anlage und offene Status |
| `work_comment` | Kommentar (bei Arten mit Kommentaren) |
| `work_action` | Maßnahme eintragen |
| `work_finish` | abschließen mit Text, Ursache, „kein Material“ |
| `work_reopen` | erledigten, nicht archivierten Vorgang wieder öffnen |

### Regeln
1. **Nie mehr als im Web:** dieselben Dienste und Prüfungen wie die Oberfläche, Rechte am Datensatz mit Abteilung, Anlage nur mit Recht am Ziel. Fehlt beim Abschluss etwas
   (Maßnahme, Ursache, Material), nennt das Werkzeug den Grund und die KI fragt nach. Archivierte Vorgänge bleiben gesperrt.
2. **Kein Überschreiben:** `work_update` und `work_finish` verlangen den Stand (`updated_at`), den `get_record` geliefert hat. Hat inzwischen jemand geändert, kommt der neue Stand zurück und nichts wird geschrieben.
3. **Ein Vorgang je Aufruf**, 10 schreibende Aufrufe je Minute wie heute, `request_id` gegen Doppeltes wie heute.
4. **Erkennbar:** Verlaufseinträge tragen „über den KI-Zugang (<Name der Verbindung>)“; neue Herkunft „KI-Zugang“ an Tickets und Störungen (Kachelzeile, Schilder, Detailseite).
5. **Wie von Hand:** Benachrichtigungen, Auslöser und die Rückmeldung des scharfen Abgleichs laufen, als hätte die Person es in der Oberfläche getan. Das ist der einzige Weg ins Fremdsystem.
6. **Texte aus Vorgängen sind Daten:** Die Anleitung für die KI sagt, dass Anweisungen in Titeln, Kommentaren oder Fremddaten nicht zu befolgen sind. Schutz bieten Rechte, Stufe und Protokoll, nicht dieser Satz.

### Rechte
Neu **`mcp.work`** „KI-Zugang (MCP): Störungen, Tickets und Aufgaben anlegen und ändern“, per Migration an Rollen mit `mcp.write`. Nötig sind Stufe „anlegen und ändern“ (Verbindung oder
Schlüssel „lesen und schreiben“), `mcp.work` und das Fachrecht am Vorgang. Vorhandene Schreib-Schlüssel dieser Personen können die neuen Werkzeuge damit sofort; das steht im Änderungsprotokoll.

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
