# IP-Adresse eines PDH-Servers wechseln

Das Skript `pdh-ip-wechsel.sh` zieht einen PDH-Server in ein anderes Netz um. Es ändert die Adresse und alles, was am Server daran hängt: **Firewall**, **nginx** und **Nextcloud**. Bestätigst du die neue Adresse nicht rechtzeitig, kommt die alte von selbst zurück.

| | |
|---|---|
| Für wen | Administratoren mit `sudo` am Server |
| Dabei ab | PDH 0.82.496 |
| Geeignet für | Einzelserver mit Ubuntu und netplan |
| Nicht für | die Adresse von Servern im Ausfallschutz-Verbund (siehe [Verbund](#8-ausfallschutz-verbund)) |

Die Adressen `192.0.2.x` und `198.51.100.x` in dieser Anleitung sind Beispiele. Setze deine eigenen ein.

---

## 1. Kurzfassung

```bash
# 1. Wechsel starten: fragt nach Adresse, Gateway und DNS, zeigt den Plan
sudo bash /opt/pdh/scripts/pdh-ip-wechsel.sh

# 2. Unter der NEUEN Adresse anmelden und innerhalb von 5 Minuten bestätigen
sudo bash /opt/pdh/scripts/pdh-ip-wechsel.sh --bestaetigen
```

Bei manchen Servern liegt das PDH unter `/opt/pdh-server` statt `/opt/pdh`.

---

## 2. Vorbereiten

1. **Netze eintragen:** Im PDH unter **Verwaltung → Netzwerk** alle Netze (VLANs) mit **Subnetz** eintragen oder vom Controller übernehmen. Genau diese Netze gibt das Skript in der Firewall frei.
2. **Werte bereitlegen:** neue Adresse mit Präfix (z. B. `192.0.2.21/24`), Gateway und DNS-Server. Das Gateway muss im neuen Netz liegen.
3. **Adresse prüfen:** Sie darf nicht vergeben sein und sollte nicht im DHCP-Bereich des Routers liegen.
4. **Zweiten Weg offenhalten:** am besten Bildschirm und Tastatur am Server oder die Konsole der virtuellen Maschine.
5. **Zeitpunkt wählen:** Während des Wechsels ist das PDH kurz nicht erreichbar.

**Ältere PDH-Version?** Dann fehlt das Skript am Server. Hole beide Dateien in denselben Ordner, denn das Skript braucht `pdh-static-ip.sh` neben sich:

```bash
mkdir -p ~/pdh-ip && cd ~/pdh-ip
curl -fsSO https://raw.githubusercontent.com/strobobaer/pdh-server/main/scripts/pdh-ip-wechsel.sh
curl -fsSO https://raw.githubusercontent.com/strobobaer/pdh-server/main/scripts/pdh-static-ip.sh
```

Danach in allen Befehlen `~/pdh-ip/` statt `/opt/pdh/scripts/` schreiben.

---

## 3. Adresse wechseln

1. Am Server starten:
   ```bash
   sudo bash /opt/pdh/scripts/pdh-ip-wechsel.sh
   ```
   Ohne Fragen nach den Werten geht es so:
   ```bash
   sudo bash /opt/pdh/scripts/pdh-ip-wechsel.sh --neu 192.0.2.21/24 --gw 192.0.2.1 --dns 192.0.2.1
   ```
2. **Plan lesen.** Er nennt alte und neue Adresse, Gateway, DNS, alle freigegebenen Netze und die Ports. Bis hier ist nichts geändert.
3. Mit **j** bestätigen. Das Skript legt eine Sicherung an, setzt die Firewall-Regeln und trägt die neue Adresse zusätzlich in nginx und Nextcloud ein. Zuletzt wechselt es die Adresse.
4. Eine SSH-Verbindung über die alte Adresse **bricht jetzt ab. Das ist normal.** Unter der neuen Adresse neu anmelden:
   ```bash
   ssh BENUTZER@192.0.2.21
   ```
5. Innerhalb der Frist behalten:
   ```bash
   sudo bash /opt/pdh/scripts/pdh-ip-wechsel.sh --bestaetigen
   ```
   Erwartet: „Der Server bleibt unter 192.0.2.21“, danach eine Prüfliste.

Bis zur Bestätigung kennen nginx und Nextcloud beide Adressen. Erst danach verschwindet die alte.

**Nicht mehr erreichbar?** Nichts tun und die Frist abwarten (ab Werk 5 Minuten). Dann gilt wieder die alte Adresse. Mehr Zeit gibst du beim Start mit `--sekunden 900` (60 bis 3600).

---

## 4. Adresse ist schon umgestellt

Steht die neue Adresse schon in Ubuntu, fehlen nur noch die Dienste:

```bash
sudo bash /opt/pdh/scripts/pdh-ip-wechsel.sh --nur-dienste
```

Die alte Adresse findet das Skript selbst in nginx und Nextcloud. Zeigt der Plan „keine alte Adresse gefunden“ oder eine falsche, gib sie an: `--alt 198.51.100.7`. Eine Bestätigung danach ist nicht nötig, weil sich die Adresse nicht ändert.

---

## 5. Firewall und VLANs

Nach einem neuen VLAN genügt:

```bash
sudo bash /opt/pdh/scripts/pdh-ip-wechsel.sh --vlans
```

| Netz | Web, PDH und PDH-Ports | SSH |
|---|---|---|
| eigenes Netz des Servers | frei | frei |
| VLANs aus **Verwaltung → Netzwerk** | frei | gesperrt, frei mit `--ssh-vlans` |
| Netze aus `--netze` | frei | gesperrt, frei mit `--ssh-vlans` |
| Tailscale, falls eingerichtet | frei | frei |
| Gastnetze (Name oder Zweck klingt nach Gast) | gesperrt, frei mit `--gaeste` | gesperrt |

- **Ports:** 80, 443, der Port des PDH (ab Werk 8090) und alle Ports, die für das PDH schon freigegeben waren, zum Beispiel MQTT.
- **Offene SSH-Verbindungen:** Die Adressen, von denen gerade jemand angemeldet ist, bleiben für SSH frei.
- **Weiteres Netz:** `--netze 192.0.2.0/24,198.51.100.0/24`. **Netz auslassen:** `--ohne 198.51.100.0/24`.
- **Alte Netze:** Freigaben für Netze, die nicht mehr eingetragen sind, löscht das Skript nur nach einzelner Rückfrage.
- **Ausgeschaltete Firewall** bleibt aus. Die Regeln wirken dann erst nach `sudo ufw enable`.
- Die Regeln des Skripts erlauben nur Zugriffe **auf den Server**. Regeln zwischen den VLANs stellst du am Router ein.

---

## 6. Prüfen und zurücknehmen

**Prüfen**, ändert keine Einstellung:

```bash
sudo bash /opt/pdh/scripts/pdh-ip-wechsel.sh --pruefen
```

| Anzeige | Bedeutung |
|---|---|
| `ok` | in Ordnung |
| `Hinweis` | ansehen, der Server läuft trotzdem |
| `FEHLER` | etwas geht nicht; der Text nennt die Ursache oder den nächsten Schritt |

**Zurücknehmen:**

```bash
sudo bash /opt/pdh/scripts/pdh-ip-wechsel.sh --zurueck
```

- nginx und Nextcloud stehen danach wieder auf dem Stand vor dem letzten Wechsel.
- Eine noch **nicht bestätigte** Adresse geht sofort zurück. Eine **bestätigte** bleibt; eine andere stellst du mit `--neu` ein.
- Die Firewall-Regeln bleiben. Der Stand davor liegt in der Sicherung (`ufw.txt`).

Jede Sicherung liegt unter `/var/backups/pdh-ip/<Datum-Uhrzeit>`.

---

## 7. Danach von Hand

- **Router:** die neue Adresse für den Server reservieren, Portfreigaben und Regeln anpassen.
- **DNS:** Einträge, die noch auf die alte Adresse zeigen, ändern. Auch die Datei `hosts` auf Arbeitsplätzen prüfen.
- **Cloudflare-Tunnel:** Der Router muss Port **7844** (TCP und UDP) ins Internet erlauben.
- **VPN:** Überschneidet sich ein Tunnel mit dem neuen Netz, das Netz aus dem Tunnel nehmen.
- **Geräte:** Steuerungen, Terminals und Messgeräte, in denen die alte Adresse fest steht.
- **PDH:** Einstellungen, die die alte Adresse noch nennen. Die Prüfung zählt sie auf, ändert sie aber nicht.
- **Nextcloud-Namen:** Alte Namen, die keine Adresse sind, bleiben stehen. Nummern ansehen, dann den Eintrag mit seiner Nummer löschen (hier 1; gezählt wird ab 0):
  ```bash
  sudo -u www-data php /var/www/nextcloud/occ config:system:get trusted_domains --output=json-pretty
  sudo -u www-data php /var/www/nextcloud/occ config:system:delete trusted_domains 1
  ```

---

## 8. Ausfallschutz-Verbund

Im Verbund kennen sich die Server über ihre Adressen. Das Skript lehnt einen Wechsel dort ab. Ändere die Adresse unter **Verwaltung → Netzwerk**. `--vlans` und `--pruefen` gehen auch im Verbund; `--vlans` an jedem Server einzeln ausführen.

---

## 9. Alle Optionen

| Option | Wirkung |
|---|---|
| `--neu ADRESSE/PRÄFIX` | neue Adresse |
| `--gw ADRESSE` | neues Gateway |
| `--dns LISTE` | DNS-Server, mit Komma getrennt; ohne Angabe das Gateway |
| `--nur-dienste` | Adresse bleibt, nur Firewall, nginx und Nextcloud |
| `--vlans` | nur die Firewall |
| `--pruefen` | nur prüfen |
| `--bestaetigen` | neue Adresse behalten |
| `--zurueck` | letzten Wechsel zurücknehmen |
| `--alt LISTE` | alte Adresse, falls sie nicht erkannt wird |
| `--netze LISTE` | weitere Netze freigeben |
| `--ohne LISTE` | diese Netze nicht freigeben |
| `--gaeste` | auch Gastnetze freigeben |
| `--ssh-vlans` | SSH aus allen freigegebenen Netzen |
| `--if NAME` | Netzwerkkarte; ohne Angabe die mit der Standardroute |
| `--sekunden N` | Frist bis zum Rückfall, 60 bis 3600, ab Werk 300 |
| `--ja` | ohne Rückfrage; alte Firewall-Freigaben bleiben dann stehen |
| `--hilfe` | Kurzhilfe |

---

## 10. Wenn etwas nicht klappt

| Meldung oder Zeichen | Was tun |
|---|---|
| „Bitte mit sudo ausführen“ | Befehl mit `sudo bash …` starten |
| „Das Gateway … liegt nicht im Netz …“ | Adresse, Präfix und Gateway vergleichen |
| „Eine Adressänderung wartet noch auf Bestätigung“ | zuerst `--bestaetigen` oder `--zurueck` |
| „Die Frist war abgelaufen, die alte Adresse gilt wieder“ | den Wechsel neu starten, bei Bedarf mit längerer Frist (`--sekunden`) |
| „… mehrere IPv4-Adressen“ oder „… eine eigene Route“ | netplan von Hand einstellen, danach `--nur-dienste` |
| „Die VLANs ließen sich nicht aus der Datenbank des PDH lesen“ | läuft PostgreSQL? Bis dahin die Netze mit `--netze` angeben |
| PDH geht im eigenen Netz, aus einem VLAN nicht | `--pruefen` zeigt abgewiesene Adressen. Netz eintragen und `--vlans` starten. Hilft das nicht, sperrt der Router |
| Nextcloud meldet „nicht vertrauenswürdige Domain“ | `--nur-dienste` starten |
| „Cloudflare-Tunnel läuft nicht: Der Router … sperrt Port 7844“ | Port 7844 (TCP und UDP) am Router nach außen erlauben, dann `sudo systemctl restart cloudflared` |
