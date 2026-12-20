# VM-Export und -Import (Umzug und VM-Sicherung)

Stand 20.12.2026. Entschieden vom Anwender: Transport **externes USB-Laufwerk**, Adresse **neu oder alt wählbar**, Export **nur von Hand**.

## Ziel
Die PDH-VM (`pipi`) lässt sich mit fertigen Skripten auf ein USB-Laufwerk sichern und auf einem anderen Hyper-V-Server wieder in Betrieb nehmen – ohne dass zwei Server gleichzeitig dieselbe Adresse oder denselben Cloudflare-Tunnel nutzen.

## Bausteine
1. `scripts/export-pdh-vm.ps1` (Hyper-V-Host, als Administrator)
   - Parameter: `-Name`, `-Ziel` (Ordner auf dem USB-Laufwerk), `-Gestoppt` (VM vorher herunterfahren, empfohlen für Umzug), `-Behalten` (Anzahl alter Exporte, Vorgabe 2), `-Yes`, `-Plan`.
   - Prüft Administrator, Hyper-V-Modul, VM vorhanden, Ziel beschreibbar, freier Platz (≥ Größe der VHDX + 10 %).
   - Live-Export nur mit Produktionskontrollpunkt (Hinweis im Skript); Standardkontrollpunkte werden abgelehnt.
   - Exportiert nach `<Ziel>\<Name>\<Zeitstempel>\`, schreibt `export.json` (Name, Zeit, Version aus `/health` falls erreichbar, Prüfsummen der VHDX) und prüft nach dem Export die Dateigröße.
   - Räumt nur eigene, ältere Exporte desselben Namens im Ziel auf (Behalten-Zahl), nie andere Ordner.
   - Schreibt `<Ziel>\<Name>\letzte-vm-sicherung.txt` (Zeitstempel) für die Überwachung.
2. `scripts/import-pdh-vm.ps1` (neuer Hyper-V-Host, als Administrator)
   - Parameter: `-Quelle` (Exportordner), `-VmPfad`, `-SwitchName`, `-NeuerName` (optional), `-Adresse alt|neu`, `-Plan`, `-Yes`.
   - `Import-VM -Copy -GenerateNewId`; Netzwerkkarte zuerst **abgehängt**, VM startet ohne Netz.
   - Bei `-Adresse alt`: fragt bestätigend, ob die alte VM sicher aus ist; erst dann Karte verbinden.
   - Bei `-Adresse neu`: Anleitung/Befehl, die IP in der VM (netplan) zu ändern (`pdh-set-ip.sh` falls vorhanden, sonst Hinweis auf die Seite „Server-IP“ im PDH), danach Karte verbinden.
   - Gibt zum Schluss die Checkliste aus.
3. Handbuch: Abschnitt im Kapitel Ausfallschutz („VM sichern und umziehen“), Checkliste:
   `/health` ok, nur **ein** Tunnel-Connector (`cloudflared` auf der alten Maschine gestoppt), Nextcloud `status.php`, Valkey, Freigabe MiniWin, Firewall (`ufw status`), Ausfallschutz-Lauf, Uhrzeit/Zeitzone.
4. Überwachung: Die Markierungsdatei wird bewusst nur vom Skript geschrieben; die Anzeige im PDH ist ein **Folgepunkt** (eigenes Paket).

## Nicht enthalten
Keine Aufgabenplanung, kein automatischer Export, keine Änderungen am Server-Code (reine Skripte plus Handbuch/Änderungsprotokoll).

## Sicherheit
Nichts wird gelöscht außer eigenen älteren Exporten im Ziel; jede Löschung zeigt vorher die Pfade. Keine Zugangsdaten in Skripten. VM-Exporte enthalten alle Daten und Schlüssel: Laufwerk verschlüsseln (BitLocker) – Hinweis im Skript und Handbuch.
