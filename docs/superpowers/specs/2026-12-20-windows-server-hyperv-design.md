# Windows Server für die PDH-VM und pdhnas (Entwurf)

Stand 20.12.2026. Wunsch des Anwenders: Der bisherige Server 10.10.0.202 wird ein **Windows Server** (Testversion 180 Tage, später Schlüssel) **nur** mit der PDH-VM (Hyper-V) und der Freigabe **pdhnas**.

## Ausgangslage
- Eine Platte, 1,9 TB, keine Ausfallsicherheit. Ein USB-Laufwerk (430 GB) kommt als zweites Ziel dazu, MiniWin bleibt Sicherungsziel.
- Die VM `pipi` (Ubuntu 26.04) wird mit `export-pdh-vm.ps1` / `import-pdh-vm.ps1` umgezogen; die Freigabe `pdhnas` löst `\\10.10.0.130\pdh-pipi` ab.

## Aufteilung der Platte (bei der Installation)
`C:` 150 GB System, `D:` 450 GB VM-Speicher, `E:` Rest (ca. 1,3 TB) für `pdhnas`.

## Baustein: `scripts/setup-pdh-server.ps1` (als Administrator, mit `-Plan` und `-Yes`)
- Prüft Windows Server, Administrator, Laufwerke `D:` und `E:`, Virtualisierung in der Firmware.
- Installiert die Hyper-V-Rolle (Neustart-Hinweis), legt Ordner `D:\Hyper-V\VM` und `D:\Hyper-V\Disks` als Standardpfade fest.
- Legt `E:\pdhnas` mit vier Unterordnern und vier SMB-Freigaben an (Anwenderwunsch 20.12.2026): `Datensicherung` (Ziel des Ausfallschutzes), `Daten`, `Dokumentenablage`, `Import_Export` (für Import-/Export-Verbindungen). Alle: nur SMB 3, Verschlüsselung an, Gastzugriff aus, zugriffsbasierte Aufzählung. „Jeder“ und „Benutzer“ werden entfernt.
- Konten: Benutzer `pdhsync` (lokal, Kennwort nur auf Nachfrage im Skript, nie ausgegeben) darf (ändern) nur auf `Datensicherung` und `Import_Export`; lokale Gruppe `PDH-Nutzer` (wird angelegt, Mitglieder trägt der Anwender ein) nur auf `Daten` und `Dokumentenablage`; Administratoren überall Vollzugriff (NTFS und Freigabe).
- Hartes Kontingent nur auf `Datensicherung` über FSRM (`-DatensicherungGB`, Vorgabe 500); fehlt die Rolle oder scheitert die Installation, gibt es einen Hinweis, keinen Abbruch.
- Das Netzlaufwerk im PDH für den Ausfallschutz zeigt auf `\\<Server>\Datensicherung`.
- Firewall: SMB nur aus `10.10.0.0/24`, `10.10.10.0/24`, `10.10.20.0/24`; Remotedesktop nur aus dem LAN.
- Energieplan „Höchstleistung“, Festplatte nie abschalten, Netzwerkkarte ohne Energiesparen.
- Defender-Ausnahme für die VM-Ordner und `vmms.exe`, `vmwp.exe`.
- Automatischer Start der VM mit dem Server (`AutomaticStartAction`), sauberes Herunterfahren (`AutomaticStopAction = Shutdown`).
- Schreibt die Ablaufzeit der Testversion (`slmgr /dlv`) in `C:\pdh-server-info.txt` und warnt 30 Tage vorher per Aufgabe im Ereignisprotokoll.
- Gibt am Ende die Checkliste aus (Import der VM, Netzlaufwerk im PDH umstellen, Sicherung, Probe-Wiederherstellung).

## Nicht enthalten
Keine Installation von Windows selbst, kein Löschen von Daten, keine Änderungen an 202 vor der Neuinstallation. Das Wiederherstellen der Sicherung und das Umstellen des Netzlaufwerks im PDH bleiben von Hand.

## Sicherheit und Betrieb
- Sicherung und VM liegen im selben Gerät: zweites Ziel (MiniWin, USB-Export) bleibt Pflicht (Handbuch-Hinweis).
- Vor dem Überschreiben von 202: Wiederherstellungsprobe der `pipi`-Sicherung und geprüfte Kopie aller noch benötigten Daten.
