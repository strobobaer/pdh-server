# Cloudflare WARP, Etappe 2: Terminals ohne Person (0.82.534)

Entwurf: `docs/superpowers/specs/2026-12-30-cloudflare-warp-design.md`, Abschnitt 5.4. Etappen 3 bis 6 werden hier nicht gebaut; sie
hängen laut Entwurf an einer Probe mit echtem Konto.

## Quellen (Herstellerdokumentation, gelesen am 31.12.2026)

| Aussage | Quelle |
|---|---|
| Kopfzeilen `CF-Access-Client-Id` und `CF-Access-Client-Secret`; Regel mit Aktion „Service Auth“; Geheimnis nur einmal sichtbar; Laufzeit in Stunden; „refresh“ verlängert ohne neues Geheimnis; „rotate“ behält die Client-ID, das alte Geheimnis gilt bis `previous_client_secret_expires_at` weiter (1 Stunde bis 30 Tage) | <https://developers.cloudflare.com/cloudflare-one/access-controls/service-credentials/service-tokens/> |
| `GET/POST /accounts/{id}/access/service_tokens`, `DELETE …/{token}`, `POST …/{token}/refresh`, `POST …/{token}/rotate`; Felder der Antworten; Recht „Access: Service Tokens Write“ | <https://developers.cloudflare.com/api/resources/zero_trust/subresources/access/subresources/service_tokens/> |
| Nachweis eines Dienst-Tokens: `common_name` = Client-ID, `sub` leer, keine `email`, `type` = `app` | <https://developers.cloudflare.com/cloudflare-one/access-controls/applications/http-apps/authorization-cookie/application-token/> |
| Regel `{"service_token":{"token_id":"…"}}`, Entscheidung `non_identity`; `any_valid_service_token` ließe jeden Token zu | <https://developers.cloudflare.com/api/resources/zero_trust/subresources/access/subresources/policies/methods/create/> und <https://developers.cloudflare.com/cloudflare-one/access-controls/policies/> |
| Anwendung: `session_duration`, `service_auth_401_redirect` | <https://developers.cloudflare.com/api/resources/zero_trust/subresources/access/subresources/applications/methods/create/> |

Nicht dokumentiert und deshalb nicht behauptet: ob sich ein noch in einer Regel stehender Token löschen lässt; ob „Gateway“ zusammen
mit einem Dienst-Token gilt; was ein zweites „rotate“ mit einem noch laufenden alten Geheimnis macht. Das PDH nimmt den Token deshalb
zuerst aus der Regel, verlangt kein Gateway und erneuert nie, solange die letzte Erneuerung nicht am Terminal bestätigt ist.

## Entscheidungen

1. **Ein zweiter Zugang derselben Art, kein zweiter Code.** `warpLane` führt Stand, Eingang und Lauf je Art (`""` Geräte, `"terminal"`).
   Eigener Name (Vorschlag `terminal.<Domain>`), eigene Einstellung `warp.terminals`, eigene Kennzeichen bei Cloudflare
   (`PDH: WARP-Terminal …`). Kein Terminal steht je in der Regel der Personen und umgekehrt.
2. **Regel:** `non_identity` mit genau den Token der zugelassenen Terminals. Alles andere (allow, bypass, jeder Token, weitere Bedingung)
   schließt den Zugang.
3. **Eingang** unter dem Terminal-Namen, alle Punkte zugleich: Nachweis für diese Anwendung ohne Person; Client-ID eines nicht gesperrten,
   nicht abgelaufenen Zugangs eines aktiv gekoppelten Terminals; Sitzung **desselben** Terminals (auch hinter einer kurzen Sitzung einer
   Person am Terminal); Regel vor höchstens 15 Minuten geprüft. Ohne Sitzung sind nur Geräte-Anmeldung und Geräte-Schnittstelle
   erreichbar, und dort muss das Geheimnis zum selben Terminal gehören. Vertauscht: abgewiesen, protokolliert und gemeldet.
4. **Karten:** „nur Tailnet“ bleibt Vorgabe. Zweite Stufe in einem **eigenen** Schlüssel; er wirkt nur zusammen mit „nur Tailnet“. Ein
   älterer Server liest dann weiter „nur Tailnet“. Auch wenn „nur Tailnet“ aus ist (dann
   gehen Karten sonst an gekoppelten Terminals von überall), nimmt das PDH über diesen Weg ohne die zweite Stufe keine Karte. Einschaltbar nur, wenn in den letzten 10 Minuten ein Terminal mit allen Punkten kam.
5. **Übergabe:** Das Geheimnis liegt verschlüsselt in `warp_terminals`, bis das gekoppelte Terminal es mit seinem Geräte-Geheimnis abholt
   und bestätigt; danach wird es gelöscht. Nur verschlüsselt (https im Haus), über das Tailnet oder den eigenen Terminal-Zugang.
6. **Erneuern:** Laufzeit 2160 h (90 Tage). Ab 45 Tagen Rest: verlängern, dann neues Geheimnis, das alte gilt 30 Tage weiter. Nur wenn das
   Terminal in den letzten 30 Tagen da war. Ab 30 Tagen Rest Warnung.
7. **Sperren:** zuerst im PDH (wirkt sofort, auch auf offene Verbindungen), dann Regel, dann Token löschen. Entkoppeln, Sperren und Löschen
   des Geräts wirken ebenso.
8. **Recht:** `system.warp` wie im Entwurf (kein neues Recht), nur die Beschreibung nennt jetzt auch Terminals.
   Nachgebessert nach zwei Prüfungen:
   - **Abholen und Bestätigen** laufen in einer Transaktion, die Gerät (samt Benutzer) und Zugang sperrt; Entkoppeln und Löschen sperren den
     Zugang in derselben Transaktion wie das Gerät, in derselben Reihenfolge.
   - **Eingang** = zugelassene Zeilen aus dem Konto des Zugangs, deren Token nach dem Schreiben in der Regel nachgelesen und danach von außen
     geprobt sind (`Proven`). Von selbst wird die Liste nur kürzer. Zusätzlich fragt jede Anfrage die Datenbank (`warpTermCurrent`).
   - **Verbund:** Der passive Server bedient keine Terminals (Eingang nur bei sicherer Amtszeit). Direkt nach einem Rollentausch gilt der
     gemerkte Stand höchstens 5 s; die Abfrage je Anfrage weist in dieser Zeit ab, weil die Datenbank dort nur noch mitliest.
   - **Löschen, Verlängern, neues Geheimnis** nur mit Konto, gemerkter Kennung und genauem Namen. Token ohne gemerkte Kennung nennt die Seite.
   - **Bei Cloudflare abgeschaltet** bleibt im PDH abgeschaltet, bis jemand „Wieder freigeben“ (Regel und Probe) oder „Ersetzen“ drückt.
   - **Bremse:** je geprüftem Terminal oder je wirklicher Adresse; Koppeln über Cloudflare oder einen Proxy zählt zusätzlich gemeinsam, weil
     Kopplungscodes kurz sind und viele Adressen sonst viele Versuche gäben.
   - **Erneuern** zählt jede Meldung am PDH als „da“, Karten nur Besuche über Cloudflare.
9. **Migration 730** `warp_terminals`, 731 Beschreibung des Rechts.

Das Programm am Terminal ist ein eigenes Repository; die Schnittstelle dafür steht in `docs/terminal-cloudflare-api.md`.

## Schritte

1. Cloudflare-Funktionen und `cfaccess.VerifyService`, Tests zuerst.
2. `warpLane`; vorhandene Tests müssen unverändert grün bleiben.
3. Tabelle, Token anlegen, Übergabe, Sperren, Erneuern, Meldungen.
4. Eingang und Kartenregel.
5. Seite, Menüband, Widget, Handbuch, Übersetzungen, Änderungsprotokoll.
6. Migrationen zweimal gegen frisches PostgreSQL 18, volle Tests, Browserprüfung.

## Nur mit echtem Konto oder Raspberry Pi prüfbar

Annahme des Dienst-Tokens durch Cloudflare, Überlappung beim Erneuern, Verhalten der Terminal-Software (Kopfzeilen senden, Geheimnis
ablegen), Karten am echten Leser über diesen Weg.
