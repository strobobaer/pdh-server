# IP-Adressen des Servers selbst bearbeiten (Kurzentwurf)

Stand 19.12.2026, Branch `docs/server-ip-bearbeiten` ab `main` c27228dc. Nur Entwurf, noch nichts gebaut.
Wunsch des Anwenders (19.12.2026): „Ich meine die nicht vorhandene bearbeiten bei den ipadressen des Servers selbst“ –
Seite Verwaltung › Netzwerk, Karte „Dieser Server“.

## 1. Bestand (am Code gelesen)

- Karte: `internal/web/network_server.go` (Routen `/admin/network/server/fix|dns|confirm`), Vorlage `web/templates/widgets/network_parts.gohtml`.
  Rechte: `canServerConfig` = Rolle Administrator **und** `system.server_config` (nicht `system.network_admin`, das gilt nur für VLAN/WLAN-Löschen).
- Zustand: `internal/hostnet` (`Summary`: Schnittstelle der Standardroute, IPv4 mit Präfix, Modus static/dhcp/unknown, Gateway, DNS, IPv6 nur zur Anzeige, `Netplan`).
- Ausführung: Update-Agent `cmd/update-agent/net.go` (`/v1/net/apply|confirm|status`) ruft `scripts/pdh-static-ip.sh --auto` per `systemd-run` im Host auf.
  Das Skript schreibt `90-pdh-static.yaml`, stellt vorher einen **eigenen systemd-Wecker** (Rückfall nach 120 s ohne Bestätigung, übersteht Neustart über `--resume`),
  hält den Stand in `/var/lib/pdh-net/state`; gemeinsame Sperre `lockNet` (nie parallel zu PDH-/OS-Update).
- Heute möglich: „Jetzige Adresse fest einstellen“ (DHCP → statisch, **gleiche** Werte) und DNS ändern. Der Agent lehnt sonst ab
  (`--ip`/`--gw`/`--if` nur mit den jetzigen Werten). Die Konsolen-Variante des Skripts kann andere Werte, verweigert im Verbund aber ohne `--force`.
- Verbund: pdh-ha meldet `maint`, `busy`, Rolle, Partner gesehen; am aktiven Server schaltet der Agent die Wartung des Ausfallschutzes selbst ein
  (`maint_seq`), Sperrgründe stehen in `netHA.refusal()` / `netServerBlocked`.

## 2. Ziel und Abgrenzung

Neue Taste „Bearbeiten“ an der Adresszeile der Karte (Stufe 2, bisher ausdrücklich kein Auftrag). Bearbeitbar:

1. IPv4-Adresse und Präfix, Gateway, DNS (1–3), Suchdomäne (freiwillig) – für die **Schnittstelle der Standardroute**; Wechsel DHCP ↔ statisch
   (zurück auf DHCP = `90-pdh-static.yaml` entfernen).
2. **Nicht** in diesem Paket: IPv6 (bleibt Anzeige, SLAAC), andere/mehrere Schnittstellen, Bonds, VLAN-Tags, Routen. Schnittstellenwahl nur Anzeige.
3. Nur Ubuntu mit netplan/systemd-networkd (wie heute); Docker-Testsystem: Taste ausgeblendet.

Gesamtplan nach Betriebsart:

| Betriebsart | Verhalten |
|---|---|
| Einzelserver (systemd, z. B. 202) | Ändern erlaubt, wenn Frage 1 mit Ja beantwortet wird; sonst nur anzeigen. Bis zur Antwort: Taste da, **nicht gebaut für 202 freigeschaltet** (siehe Abschnitt 8) |
| Verbund, passiver Server (Spiegel) | Ändern erlaubt, mit Wartung des Ausfallschutzes (wie DNS heute) |
| Verbund, aktiver Server | Erst nach Rollentausch am passiven Server oder gar nicht (Frage 2); eigene Adresse ändern heißt, dass Partner und Zeuge ihn neu finden müssen |

## 3. Sicherheitsnetz

Vor dem Anwenden (Web **und** Agent prüfen unabhängig, Agent entscheidet):

- Adresse/Präfix/Gateway syntaktisch gültig, Gateway liegt im Subnetz, Adresse ist weder Netz- noch Broadcastadresse, nicht die gemeinsame Adresse des Verbunds,
  nicht die des Partners/Zeugen (`Exclude` aus pdh-ha gibt es schon).
- **Nicht belegt:** ARP-Probe (`arping -D`) bzw. Ping auf die neue Adresse vom Host aus; belegt = Ablehnung (Hinweis: DHCP-Bereich des Routers meiden/reservieren).
- Gateway antwortet (ARP/Ping), neue DNS-Server antworten (heutige `ProbeDNS`).
- Neue Adresse im **anderen Subnetz** als bisher: eigene Warnung und zusätzliche Bestätigung („Der Server ist danach unter der alten Adresse nicht mehr erreichbar“).

Anwenden und Rückfall (Prinzip wie heute, unverändert wiederverwendet):

- Die neue Adresse ersetzt die alte (beide parallel während der Frist wäre mit netplan nicht zuverlässig); `netplan apply`,
  Wecker stellt nach 120 s die alte Datei zurück. Bestätigt wird von der **neuen** Adresse aus („Seite erreichbar – Einstellung behalten“); die Karte öffnet dazu
  einen Link auf die neue Adresse (`NetSrvWait` kennt Zieladresse bereits für die gemeinsame Adresse).
- Wer von einem anderen Rechner nicht auf die neue Adresse kommt, bestätigt nicht; nach 2 min kommt die alte zurück (auch nach Neustart des Servers).
- Eine Änderung zur Zeit (Sperre `lockNet`, Zustandsdatei); gleichzeitige Änderung an beiden Servern: nicht zulassen, solange Wartung an ist oder der Partner
  eine wartende Änderung meldet (pdh-ha-Status um `net_pending` erweitern – Teilpaket B).

Folgen für andere Dienste (müssen im Entwurf der Umsetzung geprüft werden):

- **Gemeinsame Adresse (VIP) 10.10.0.15 und Zeuge:** pdh-ha speichert die Knoten-Adressen in `node.json`/Peer-Konfiguration; Spiegelung (rsync, Zertifikate
  `mirror_certs`) und Zeugen-Verbindung hängen daran. Eigene Adresse ändern **bricht den Verbund**, bis beide Seiten die neue Adresse kennen. Das ist der
  Hauptrisikopunkt (Teilpaket C, eigener Entwurf nötig; siehe Fragen 2 und 3).
- nginx/Cloudflare-Tunnel/MQTT-Namen (`127.0.0.1`-Ziele seit 0.82.15 – unkritisch), Zertifikate mit IP im SAN (prüfen), DNS-Einträge im Haus (UniFi/Pi-hole) –
  sind **nicht** automatisch: Hinweis nach dem Bestätigen („DNS-Name im Router/UniFi nachziehen“).
- SSH-/Terminal-Sitzungen reißen ab; Kioskterminals und Schoner-PCs, die per fester Adresse verbunden sind, melden sich neu (Hinweis in der Karte, wer das ist, ist
  aus `last_origin` teilweise ableitbar).
- Laufende Browsersitzungen: PDH-Anmeldung bleibt gültig (Token), die Seite lädt unter der neuen Adresse neu.

## 4. Rechte

- Bisher `canServerConfig` (Administrator + `system.server_config`). Empfehlung: **beibehalten**, kein neues Recht, keine Abteilungsebene (Gerät gehört dem Betrieb).
- Zusätzlich zur Rolle: Bestätigung mit Kennwort der angemeldeten Person (frische Anmeldung ≤ 10 min wie bei SSO-Bindung, `sso_reauth`-Muster) – Empfehlung ja,
  weil ein Fehler den Server vom Netz nimmt.
- Protokoll: je Änderung Eintrag im Server-Protokoll (wie `server-adresse: …`) mit alt/neu, Benutzer, Ergebnis.

## 5. Oberfläche

- Taste „Bearbeiten“ rechts neben der Adresse (Karte „Dieser Server“); öffnet ein Fenster/Formular der Karte (kein Menüband-Eintrag nötig; neuer Rahmen:
  zusätzlich Eintrag im Band „Netzwerk“, Gruppe Server): Felder Adresse/Präfix, Gateway, DNS 1–3, Suchdomäne, Auswahl „Fest“ / „Automatisch (DHCP)“.
- Vorher-nachher-Vorschau mit Warnungen aus Abschnitt 3, „Prüfen“ (liest nur, schreibt nichts) und „Anwenden“.
- Wartezustand wie heute (Countdown, Link zur neuen Adresse, „Einstellung behalten“); alle Texte in Du-Form, übersetzt wie die übrige Karte.
- Beide Rahmen, Fiori/Fluent, hell/dunkel, 320–1366 px; Eingabefelder mit Zahlen-/Adress-Tastatur am Handy; Tokens statt fester Farben.

## 6. Rückfallplan und Notfall

- Automatisch: Wecker (120 s), `--resume` beim Start des Agenten, Wache `netWatch` im Agenten.
- Von Hand an der Konsole: `sudo bash scripts/pdh-static-ip.sh --restore`, notfalls `/etc/netplan/90-pdh-static.yaml` löschen und `netplan apply`;
  Sicherung des Vorzustands liegt in `/var/lib/pdh-net/`. Beides im Handbuch (Kapitel „Server“) mit kompletten Befehlen.

## 7. Tests (kein echtes Netz)

- Agent: erweiterte Tabellentests in `cmd/update-agent/net_test.go` mit Skript-Attrappe (`PDH_NETPLAN_DIR`, Fake-`ip`, Fake-`arping`/`ping`, Fake-`netplan`):
  gültige/ungültige Werte, belegte Adresse, Gateway außerhalb, anderes Subnetz, Rückfall nach Frist, `--resume`, Sperre, Verbund-Sperrgründe.
- Web: `network_server_test.go` erweitern (Formularprüfung, Rechte, Sperrgründe, Vorschau); Wächter, dass kein Weg ohne `canServerConfig` ändert.
- Skript: Shell-Test gegen Verzeichnis-Attrappe (nur Git Bash). Handbuch-Test (`TestHelpCoversAllPages`), Farb-/Inline-Wächter.

## 8. Was ohne den echten Server nicht prüfbar ist

- Echtes `netplan try/apply`, systemd-networkd, Zusammenführung mit `00-installer-config.yaml`/`50-cloud-init.yaml` (schon in 0.82.4 als offen geführt;
  vor Einsatz auf 202 `/etc/netplan` nur lesend ansehen), Verhalten von ARP-Probe in VLAN/Switch-Umgebung, Wiedererreichbarkeit über Router/Firewall-Regeln,
  Verhalten von pdh-ha mit geänderter Adresse (Peers, Zeuge, Zertifikate) – nur mit zwei echten Servern. Ich habe nichts davon ausgeführt.
- Abnahme: erst am Testverbund (passiver Server), nie an 10.10.0.202 ohne Anwender und Sicherung.

## 9. Teilpakete (grobe Schätzung)

| Teil | Inhalt | Aufwand |
|---|---|---|
| A | Einzelserver/Spiegel: Skript `--ip/--gw/--if` mit Prüfungen (ARP, Subnetz), Agent-Prüfung, Formular „Bearbeiten“, Wartezustand mit Link auf neue Adresse, Handbuch, Tests | 2–3 Tage |
| B | Verbund-Sperren: pdh-ha meldet wartende Netzänderung, keine zweite Änderung am Partner, Hinweise für VIP/Zeuge | 1 Tag |
| C | Verbund-Adresse wirklich umstellen (Partner, Zeuge, Spiegelzertifikate, `node.json`) – eigener Entwurf, vorher nicht bauen | 3–5 Tage, unsicher |
| D | Rückkehr zu DHCP, Suchdomäne, Anzeige „Adresse im DHCP-Bereich?“ | 0,5 Tag |

Risiken: Aussperren (durch Wecker begrenzt, aber ein Fehler im Wecker selbst hätte dieselbe Folge wie heute), Verbundbruch (Teil C), Doppelvergabe der Adresse
(ARP-Probe erkennt nur Geräte, die gerade senden), netplan-Dateien anderer Herkunft.

## 10a. Antwort des Anwenders (19.12.2026)

„Passt baue es parallel und schnell“: Alle acht Empfehlungen gelten (1 Ja, 2 Ja, 3 Nein – passiver Server nach Teil B,
4 Ja, 5 Ja, 6 Ja, 7 Ja, 8 Ja). Teil A, B und D werden zusammen gebaut; Teil C (Verbundadresse umstellen) bekommt einen
eigenen Entwurf.

## 10. Entscheidungsfragen

1. Darf ein **Einzelserver** wie 202 die Adresse ändern? Empfehlung: Ja (gleiche Sicherung wie DNS; Rechner ohne Verbund ist der einfache Fall).
2. Im **Verbund**: Adresse nur am **passiven** Server ändern lassen (Teil A/B), den aktiven erst nach Rollentausch; die Umstellung der Verbundkonfiguration
   (Teil C) als eigenes Paket? Empfehlung: Ja.
3. Soll die Adresse im Verbund vorerst gesperrt bleiben (nur DNS/Gateway ändern), bis Teil C da ist? Empfehlung: Nein – passiver Server ja, mit Hinweis „Verbund danach
   anpassen“, aber erst nach Teil B.
4. Bestätigung mit Kennwort/frischer Anmeldung zusätzlich zur Rolle? Empfehlung: Ja.
5. Rechte: bei `canServerConfig` bleiben (Administrator + `system.server_config`) statt `system.network_admin`? Empfehlung: Ja.
6. Rückfall-Frist 120 s beibehalten, oder bei anderem Subnetz länger (z. B. 300 s, damit man den Link auf die neue Adresse in Ruhe erreicht)? Empfehlung: 300 s bei
   anderem Subnetz.
7. IPv6 und mehrere Schnittstellen weiter nur anzeigen? Empfehlung: Ja.
8. Reihenfolge: A zuerst und nur am Testverbund (passiver Server) abnehmen, 202 später durch den Anwender? Empfehlung: Ja.
