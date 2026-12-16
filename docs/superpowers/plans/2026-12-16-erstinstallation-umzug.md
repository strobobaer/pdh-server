# Erstinstallation und Umzug von 10.10.0.202 auf eine neue VM

Stand 16.12.2026. Termin unter Vorbehalt: **Dienstag, 22.12.2026**.
Ziel: **ein** neuer Server (Hyper-V-VM, Ubuntu Server, systemd), neues
Cloudflare-Konto, neue Domain. Der Verbund kommt später mit einem eigenen
neuen Server (Abschnitt 8). 202 läuft bis zum Umschalten unverändert und
bleibt danach als Rückfall stehen.

## 1. Die VM

Generation 2, Vorlage „Microsoft-UEFI-Zertifizierungsstelle“, 6 Kerne, 16 GB
fest, 500 GB VHDX dynamisch, externer Switch, automatische Prüfpunkte aus.
Im Ubuntu-Installer: `ubuntu-lv` auf die volle Größe, feste Adresse, OpenSSH,
keine Snaps, Benutzer nicht `pdh`.

Außerdem: neue Domain im neuen Cloudflare-Konto, API-Token (Zone lesen, DNS
bearbeiten, Zonen-Einstellungen bearbeiten, Cloudflare Tunnel bearbeiten), ein
Netzlaufwerk für die Sicherung auf einem anderen Gerät.

## 2. Vorher klären

| Frage | Warum |
|---|---|
| Werden Gitea, n8n, pgAdmin, code-server, Grafana, Ollama weiter gebraucht? | Ihre Daten stecken nicht in der PDH-Datensicherung |
| Wohin kommt das Netzlaufwerk `pdhnas`? | Es liegt heute auf 202 selbst |

Nextcloud enthält nach Angabe des Anwenders nur Daten aus dem PDH. Sie wird
**neu eingerichtet, nicht umgezogen**.

**Apps:** Vorher auf 202 die Liste holen und im Assistenten bei
„Nextcloud-Apps“ eintragen (ohne Angabe nur `calendar contacts deck`):

```bash
sudo -u www-data php /var/www/nextcloud/occ app:list
```

Die Einstellungen der Apps (z. B. Microsoft-Anmeldung `user_oidc`, externe
Speicher) ziehen nicht mit und werden neu eingerichtet.

## 3. Installation

```bash
curl -fsSLO https://raw.githubusercontent.com/strobobaer/pdh-server/main/scripts/pdh-erstinstallation.sh
sudo bash pdh-erstinstallation.sh
```

Rolle „Ein Server, allein“. Erwartet: am Ende „So geht es weiter“,
`http://<Adresse>:8090/health` meldet `"status":"ok"` und dieselbe Version wie
202. Dann `/setup` im Browser. **Cloudflare, Domain und Mail noch nicht
einrichten** – das Wiederherstellen überschreibt die Server-Einstellungen.

## 4. Schlüssel (vor jedem Wiederherstellen)

Ohne die richtigen Schlüssel sind gespeicherte Kennwörter, WLAN- und
VPN-Zugänge und der Schlüssel der PDH-Zertifizierungsstelle unlesbar. Es sind
drei: `PDH_SETTINGS_KEY`, `PDH_AUTH_JWTSECRET`, `PDH_CREDENTIALS_KEY`.

1. Auf 202 nachsehen (Werte bleiben in deinem Fenster, nicht verschicken):

   ```bash
   sudo grep -E '^(PDH_SETTINGS_KEY|PDH_AUTH_JWTSECRET|PDH_CREDENTIALS_KEY)=' /home/michael/pdh/.env /etc/pdh/pdh.env
   ```

   Steht ein Schlüssel in beiden Dateien, gilt der aus `pdh.env`.
2. Auf der neuen VM in `/opt/pdh-server/.env`:
   - jeden Schlüssel, der auf 202 in einer Datei steht, mit demselben Wert eintragen,
   - jeden der drei, der auf 202 in **keiner** Datei steht, hier auch entfernen
     (er liegt dann in der Datenbank und kommt mit der Sicherung).
   Dieselbe Prüfung für `/etc/pdh/pdh.env` auf der neuen VM.
3. `sudo systemctl restart pdh`

## 5. Probelauf (Wochenende)

Die VM dafür auf einen **internen Hyper-V-Switch** legen. Dann erreicht sie nur
der Hyper-V-Rechner und sie kann nichts an Mail, Fremdsystem oder Cloudflare
senden, während 202 produktiv läuft.

1. Auf 202: Datensicherung → „Jetzt sichern“ (Datenbank, Uploads,
   Chat-Dateien), Datei herunterladen.
2. Schlüssel nach Abschnitt 4.
3. Auf der VM: Datensicherung → Datei hochladen → Wiederherstellen (alle
   Teile, **ohne** „Als Testkopie“), dann `sudo systemctl restart pdh`.
4. Prüfen:
   - [ ] Anmeldung mit deinem gewohnten Konto
   - [ ] Anzahl Störungen, Tickets, Anlagen, Ersatzteile wie auf 202
   - [ ] Fotos und Anhänge öffnen
   - [ ] Zertifikate (Core-Einstellungen) und Netzwerk/WLAN zeigen keine
         Meldung „nicht lesbar“; Server-Einstellungen zeigen keine
         „nicht entschlüsselbar“
   - [ ] Sicherungs-Zeitpläne neu anlegen (kommen nicht mit)
5. Danach die VM zurücksetzen oder vor dem echten Umzug erneut
   wiederherstellen. **Erst wieder auf den externen Switch, wenn Abgleich,
   Mail und Cloudflare aus sind.**

## Stichtag 10.12.2026

Nach **jedem** Zurückspielen der Sicherung (Probelauf und Umschalten) auf der
neuen VM einmal ausführen. Alle Vorgänge samt Meldungen, Ursachen und Lösungen
bleiben vorhanden, auch die aus dem Fremdsystem.

**Sofort** nach dem Zurückspielen das PDH anhalten, damit Abgleich und
Überwachungen nicht dazwischenarbeiten, und erst nach dem Skript wieder starten:

```bash
sudo systemctl stop pdh
sudo bash /opt/pdh-server/scripts/pdh-zeiten-stichtag.sh 2026-12-10
sudo bash /opt/pdh-server/scripts/pdh-zeiten-stichtag.sh 2026-12-10 --loeschen --abschliessen
sudo systemctl start pdh
```

Reservierte Teile der erledigten Vorgänge gehen ins Lager zurück; die Anzahl
steht in der Zählung. Aufgaben der Messmittel-Kalibrierung bleiben offen.
Ändert das Fremdsystem später den Status einer dieser Meldungen und steht die
Richtung am Profil auf „beides“, schreibt das PDH „erledigt“ dorthin zurück.

Die erste Zeile zählt nur. Die zweite fragt nach `JA` und

- entfernt Zeitbuchungen und Terminal-Arbeitszeiten vor dem Stichtag,
- meldet offene Störungen, Tickets, Aufgaben, Rüstzeiten und Stillstände von
  vor dem Stichtag als erledigt (Benutzer „System“, ohne Zeit, ohne
  Benachrichtigung, ohne Rückmeldung ins Fremdsystem; laufende Zeiten enden
  eine Minute nach Beginn).

**Wartungsaufträge bleiben offen.** Sonst stünden Wartungen und Prüfungen als
durchgeführt da, die niemand gemacht hat, und der nächste Termin würde nicht
geplant. Die betroffenen Zeilen liegen vorher als CSV unter
`/var/backups/pdh-stichtag`. Erledigte Vorgänge gehen nach der eingestellten
Frist (Vorgabe 10 Tage) ins Archiv. 202 bleibt unverändert (Aufbewahrung der
Arbeitszeiten beachten).

## 6. Umschalten (Dienstag)

1. Ankündigen, dass ab Uhrzeit X nicht mehr in 202 gearbeitet wird.
2. Auf 202 frisch sichern und herunterladen, dann
   `sudo systemctl stop pdh` und den Cloudflare-Tunnel dort stoppen
   (`sudo systemctl disable --now cloudflared`).
3. Auf der VM wiederherstellen wie in Abschnitt 5 (Schlüssel prüfen).
4. Prüfliste abhaken.
5. Auf der VM Cloudflare mit neuem Token und neuer Domain einrichten,
   Adressen und Mail prüfen, Netzlaufwerk und Sicherung einschalten,
   Abgleich testen und scharf schalten.
6. Nextcloud: neue Einrichtung prüfen; ob Ordner, Kalender und Deck-Karten neu
   entstehen, ist noch offen (das PDH kennt die Kennungen der alten).
7. Geräte umstellen: PDH-App, Terminals, Nextcloud-Clients, QR-Codes und
   Direktlinks, KI-Zugang, MQTT-Name.

**Abbruch:** Ist die Prüfliste bis zur vereinbarten Uhrzeit nicht grün, auf 202
`sudo systemctl start pdh` und `sudo systemctl enable --now cloudflared`. Sobald
am neuen System gearbeitet wurde, verliert ein Zurück diese Eingaben.

Kein Umschalten ohne gelungenen Probelauf.

## 7. Was nicht mit umzieht

Nicht in der PDH-Datensicherung: `/etc/pdh` und `/opt/pdh-admin/.env` (u. a.
`N8N_ENCRYPTION_KEY`), die Daten von n8n, Grafana und pgAdmin, eigene
nginx-Seiten und Zertifikate, Tailnet-Anmeldung, die VPN-Konfiguration unter
`config/`, das ESPHome-Arbeitsverzeichnis, Gitea.

202 deshalb erst neu aufsetzen, wenn eine Woche lang nichts gefehlt hat.

## 8. Später: Verbund

Die VM wird Server 1. Der zweite Server braucht dieselbe Ubuntu-Version und
eine eigene Ausführung von `pdh-erstinstallation.sh` (Rolle „Zweiter Server“),
dazu ein Zeuge und eine freie gemeinsame Adresse. Vorher klären: nginx, Grafana
und die weiteren Dienste richtet der Beitritt auf dem zweiten Server nicht ein.
