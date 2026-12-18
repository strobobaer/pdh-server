# Pipinet (eigenes PDH-Netz): Geräteidentität mit Zertifikat und rollierendem Fingerabdruck (Entwurf)

Name des Netzes (Anwender 18.12.2026): **Pipinet**. Bestätigt am 18.12.2026: Variante Identität, Pfad `/screensaver`, übrige Vorschläge.

Stand 18.12.2026, Wunsch des Anwenders: „eine eigene Art Tailnet … ein eigenes virtuelles Netzwerk der Server
und Clienten, Terminals, externe Datenlieferanten, mit Zertifikatabsicherung und Fingerabdruck, am besten
rollierend, bei gleich bleibendem Naming“. Dazu: Bildschirmschoner über `screensaver.<Cloudflare-Domain>` **oder**
über den Pfad `/screensaver`.

**Status: Entwurf, nicht gebaut. Bestätigung des Anwenders nötig (Fragen in Abschnitt 6).**

## 1. Ausgangslage

- Heute gilt „innerhalb“ nur nach **Netzort** (private Adresse, Tailnet, `auth_origin.go`). Wer über IPv6/Cloudflare
  kommt, ist „außen“ – obwohl es ein Firmen-PC ist (Fall Bildschirmschoner 18.12.2026).
- Geräte kennen schon eigene Identitäten: Terminals (Kopplung, Kartensitzung), App (gerätegebundener Token,
  Nonce-Speicher, `X-PDH-Once`), Schoner-PC (Ausweis-Cookie `pdh_saver`). Jede Art hat ihre eigene Lösung.
- Die PKI (Core-Einstellungen → Zertifikate) kann Zertifikate ausstellen (Code-Signatur seit 0.82.217).

## 2. Ziel

Eine gemeinsame **Geräteidentität** für Server, PCs (Schoner), Terminals, App-Geräte und externe Datenlieferanten:
stabiler Name, Zertifikat, Fingerabdruck, automatische Erneuerung, Sperren – unabhängig davon, **über welchen Weg**
(intern, Tailnet, Cloudflare) die Anfrage kommt.

## 3. Empfehlung: keine neue VPN-Schicht, sondern Identität über jedem Weg

Ein eigenes Overlay (WireGuard-Koordination, Clients für Windows/Raspberry Pi/Android) wäre ein eigenes Produkt
mit hohem Betriebsaufwand; Tailscale ist bereits angebunden und kann bei Bedarf selbst gehostet werden (Headscale).
Der Mehrwert, den der Anwender beschreibt – **wer ist das Gerät, ist es vertrauenswürdig, bleibt der Name gleich** –
lässt sich **ohne** neues Netz erreichen:

1. **Name:** je Gerät eine unveränderliche Kennung (UUIDv7) und ein lesbarer, stabiler Name
   (`<art>-<name>.pipinet`, z. B. `schoner-buero1.pipinet`), nie wiederverwendet.
2. **Zertifikat:** die PDH-CA stellt je Gerät ein Zertifikat mit kurzer Laufzeit aus (Vorschlag 90 Tage); Name und
   Kennung stehen im Zertifikat (SAN), das Zertifikat gilt nur für die Geräteart (Schlüsselverwendung/Scope).
3. **Anfrage-Signatur statt reinem mTLS:** Cloudflare beendet TLS, deshalb kommt ein Client-Zertifikat dort nicht
   durch. Jede Geräteanfrage trägt daher Zeit, Einmalwert (Nonce), Pfad, Body-Prüfsumme und eine Signatur mit dem
   Geräteschlüssel; der Server prüft Signatur, Zertifikatskette, Sperrliste und Scope. Das Muster gibt es schon
   (App: Nonce-Speicher, gerätegebundener Token). Funktioniert über jeden Proxy.
4. **Rollierender Fingerabdruck:** Das Gerät erneuert sein Zertifikat ab 30 Tage vor Ablauf selbst, signiert mit
   dem noch gültigen alten Schlüssel (neuer Schlüssel, neues Zertifikat, **gleicher Name und gleiche Kennung**).
   Der Server hält den **aktuellen und den vorherigen** Fingerabdruck gültig (Überlappung 7 Tage), danach nur den
   neuen. Fingerabdruck und Ablauf stehen je Gerät in der Oberfläche; Abweichungen lösen eine Meldung aus.
5. **Server prüfen (Gegenrichtung):** Geräte pinnen die PDH-CA und den Fingerabdruck des Server-Zertifikats
   (aktuell und nächster, rollierend wie oben); Warnung bei unerwartetem Zertifikat (z. B. Mitleser).
6. **„Innerhalb“ durch Identität:** Eine gültige Geräteidentität der Art Schoner-PC oder Terminal gilt für die
   **Anmeldung dieses Geräts** als vertrauenswürdig, unabhängig vom Netzort. Das heißt nicht „Benutzer innen“:
   Benutzer-Anmeldung und die Bremse bleiben wie in 0.82.112 (`checkPassword`, Zonen).

## 4. Erreichbarkeit: `screensaver.<Domain>` oder `/screensaver`

| | Unterdomäne `screensaver.<Cloudflare-Domain>` | Pfad `/screensaver` |
|---|---|---|
| Cloudflare | eigene Tunnel-Zeile + DNS-Eintrag nötig (wie MQTT-Name, Punkt 20) | läuft über die vorhandene Adresse |
| Zertifikat | zusätzliches Namenszertifikat | keines |
| Trennung | getrennter Host, Regeln je Host möglich (z. B. Cloudflare-Access nur dort) | gleiche Herkunft wie das PDH, Pfadregeln |
| Aufwand | höher | gering |

**Empfehlung:** erst Pfad `/screensaver` (durch Geräteidentität geschützte Schnittstelle unter einem Präfix,
`gateRules`), Unterdomäne optional später; beides nutzt dieselbe Identität.

## 5. Teilpakete

1. **ID-1 Grundlage:** Tabelle `device_identities` (Kennung, Art, Name, Fingerabdruck aktuell/vorher, Ablauf,
   gesperrt), Ausstellen und Erneuern über die PKI, Anfrage-Signatur-Middleware (`devicesig`), Sperrliste, Seite
   Verwaltung → Geräteidentitäten (Recht `devices.admin`), Handbuch.
2. **ID-2 Schoner-PC:** Programm erzeugt Schlüssel, bekommt Zertifikat beim Koppeln, Pfad `/screensaver`, Zone
   durch Identität; der Download-Befehl braucht dann keine Netzort-Ausnahme mehr.
3. **ID-3 Terminals und App:** vorhandene Kopplung auf die gemeinsame Identität umstellen (Rückfall bleibt eine
   Nebenversion).
4. **ID-4 Externe Datenlieferanten:** eigene Identitäten mit engem Scope (nur Schreiben in Importwege), Ablauf und
   Rotation, Meldung vor Ablauf.
5. **ID-5 Server untereinander und Zeuge:** Server-Zertifikate mit rollierendem Fingerabdruck, Pinning in
   Geräten. (Der Verbund nutzt heute eigene Wege – hier nur anbinden, nichts ersetzen.)

## 6. Fragen an den Anwender

1. **Variante bestätigen:** Identität (Zertifikat + Signatur) über den vorhandenen Wegen statt eines eigenen
   Overlay-Netzes? (Ein echtes Overlay bliebe als Ausbau mit Headscale möglich.)
2. **Erreichbarkeit:** zuerst Pfad `/screensaver` (Empfehlung), Unterdomäne später?
3. **Laufzeit:** Zertifikat 90 Tage, Erneuerung ab 30 Tage davor, Überlappung 7 Tage – passt?
4. **Namensschema:** `<art>-<name>.pipinet` und Kennung unveränderlich – oder eigene Domain für die Namen?
5. **Reihenfolge:** ID-1 und ID-2 (Schoner-PC, löst den aktuellen Fall) zuerst, dann Terminals/App, dann
   Datenlieferanten?
6. **Externe Lieferanten:** Sollen sie ein Zertifikat vom PDH bekommen (Empfehlung) oder weiter Schlüssel/Token?

## 7. Nicht dabei

Kein eigenes VPN-Protokoll, keine Namensauflösung außerhalb des PDH, keine Ersetzung der Benutzer-Anmeldung,
keine Änderung an Tailscale. Sicherheitsprüfung (Opus) ist vor dem Bau von ID-1 Pflicht.

## 8. Tailnet bleibt für Service und Support (Anwender 18.12.2026)

Pipinet ersetzt das Tailnet nicht. Das Tailnet (Tailscale) bleibt als Weg für **Service und Support**
(Wartungszugang, SSH, Terminal zum Host, Fernhilfe durch den Anbieter) und als Zone „innerhalb“ für Terminals
erhalten. Pipinet regelt, **welches Gerät** zum PDH gehört; das Tailnet regelt, **wer zu Service-Zwecken** an die
Server kommt. Beide laufen nebeneinander. In der Verbindungsauswahl des Bildschirmschoners (0.82.245) bleibt das
Tailnet wählbar, die Seite „Tailnet“ (0.82.127) bleibt unverändert.
