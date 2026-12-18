# SSH-Schlüssel (0.82.250)

Auftrag (Anwender 18.12.2026): Schlüsselerstellung und Übernahme im SSH-Zugang über Cloudflare, Schlüssel mit Adminrechten anzeigen.

## Gebaut
- Update-Agent (`cmd/update-agent/ssh_key_api.go`): `/v1/ssh/key`, `generate`, `adopt`, `remove`. Schreibt nur ins Dienstkonto (`termAccountFor`, nie root), nur systemd, `os.Root` gegen Symlinks, Besitzer- und Rechteprüfung, temporäre Datei 0600 + Rename, Sicherung `authorized_keys.pdh-bak-<Zeit>` (letzte 5), vorhandene Zeilen bleiben, idempotent (Fingerabdruck über alle Zeilen).
- Prüfung der öffentlichen Zeile: eine Zeile, keine Optionen/Befehle, erlaubte Arten (ed25519, ecdsa, rsa >= 3072, sk-*), keine Zertifikate/DSA, <= 4096 Byte; die Zeile wird neu aufgebaut mit Marke `pdh-ssh-key`. Nie in eine Shell.
- Entfernen nur für Zeilen mit Marke und passendem Fingerabdruck.
- Web (`internal/web/ssh_key.go`, Karte `ssh_card.gohtml`, `pdh-ssh.js`): Zustand kein Schlüssel / übernommen / abweichend / nicht verfügbar; Anzeige von öffentlichem Schlüssel und Fingerabdruck nur mit `system.ssh` und `system.cloudflare` überall; Schreibwege mit Kennwortabfrage, gesperrt am Spiegel und in der Wartung; Gate-Regel in `perm_gate.go`.
- Keine Migration, kein neues Recht.

## Entscheidung privater Schlüssel
Der Browser-Client des Admins braucht einen privaten Schlüssel; deshalb gibt es das Erzeugen. Der private Teil existiert nur in der einen Antwort (`no-store`, `hx-history=false`), wird nirgends gespeichert oder protokolliert, im Agenten werden Schlüssel- und PEM-Puffer überschrieben (die Antwort-Zeichenkette nicht, siehe K2), in der Karte nach 5 Minuten bzw. beim Verlassen entfernt, mit Download. Bevorzugt ist die Übernahme eines eigenen öffentlichen Schlüssels, dann sieht der Server nie einen privaten.

## Nachbesserung nach der unabhängigen Prüfung (W1–W3, K1–K10)
- W1: Alle Dateizugriffe über geöffnete Handles. Heimverzeichnis und `.ssh` als `os.Root`, am Handle geprüft (`Stat(".")`); `authorized_keys` mit `O_NOFOLLOW` geöffnet, Art, Besitzer, Zahl der harten Verweise (nur Linux) und Größe am Handle (`f.Stat`); neue Dateien mit `O_EXCL|O_NOFOLLOW` im geöffneten `.ssh`, Besitzer per `fchown` am Handle, Umbenennen im selben Handle; kein `chown` über einen Pfad mehr. `.ssh` wird beim Anlegen per Handle gesetzt.
- W2: Erzeugen, Übernehmen, Entfernen nur mit `services.terminal` überall (nie Systembenutzer) zusätzlich zu `system.ssh` + Cloudflare; Anzeige bleibt bei den bisherigen Rechten. Migration 348 unverändert; Hinweis in Handbuch und Karte.
- W3: Agent setzt `from="127.0.0.1,::1"` selbst, Haken „auch direkt im Firmennetz“ (Vorgabe aus). „Eigen“ = Kennzeichnung plus keine oder genau diese Option; Aufrufer-Optionen bleiben abgelehnt. Befehl unter „So benutzt du ihn“ nutzt `cloudflared access ssh` bzw. bei direkt normales `ssh`. Dauerhafter Hinweis zum Geltungsbereich, solange ein PDH-Schlüssel steht. Schon vorhandener Schlüssel mit anderer Einschränkung wird beim erneuten Übernehmen nicht umgeschrieben („schon vorhanden“); erst entfernen, dann neu übernehmen.
- K1: Vor dem Ersetzen wird Größe und Änderungszeit erneut verglichen (409, nichts geschrieben) statt flock. K2: Schlüssel-, PEM- und Blockpuffer werden überschrieben; die Antwort-Zeichenkette und die JSON-Puffer der Standardbibliothek lassen sich nicht überschreiben (nicht als „genullt“ zu verstehen; sie bleiben bis zur Speicherbereinigung). K3: privater Schlüssel nur Herunterladen. K4: Agent lehnt UID 0 / root selbst ab. K5: Kennwort-Fehlertexte für Schlüssel. K7: Wer nur lesen darf, bekommt neutrale Sätze ohne Kontoname und Abweichung. K8: Übertragungsfehler zum Agenten nur im Protokoll, Anzeige allgemein. K10: Kürzen nach Zeichen (Web: `sshTrunc`, Agent: Kommentar).
- K6, K9, K11, K13, K14: im Prüfbericht genannt; die Einzelpunkte lagen dieser Nacharbeit nur als Kennungen vor und sind nicht eigens bearbeitet worden (siehe Bericht an den Auftraggeber).
- Tests: Agent `ssh_key_api2_test.go` (restrict, cert-authority, *-cert-v01, DSA, no-touch-required, Tab/Leerraum, Kommentar mit Kennzeichnung, from=-Option, gekennzeichnete Zeile mit fremden Optionen bleibt, gleichzeitige Änderung 409, harte Verweise, root); Web `ssh_key_test.go` (Terminal-Recht, direct, Cache-Control no-store, Same-Origin/HX-Request/Sec-Fetch-Site, neutrale Texte, Agentenfehler ohne Interna, Zeichen-Kürzen). Der Test für harte Verweise nutzt eine Naht, weil Windows keine Link-Zahl liefert; `O_NOFOLLOW`/Besitzer/Symlink-Fälle laufen nur unter Linux.

## Nachprüfung 2 (W-A, K-A bis K-E)
- W-A: `.ssh` wird unter Linux über einen echten Verzeichnis-Deskriptor angelegt (`unix.Mkdirat`, `Openat` mit `O_DIRECTORY|O_NOFOLLOW`), `fchown` erst nach der Prüfung am Handle: Art Ordner, Besitzer = dieser Prozess, `Nlink==2`, leer, gleiche Kennung (Gerät/Inode) wie der Eintrag im Heimverzeichnis ohne Verknüpfung (`ssh_key_mkdir_linux.go`). Andere Betriebssysteme: einfacher Weg nur für Entwicklung.
- K-A: Die Annahme, `O_NOFOLLOW` an `os.Root.OpenFile` schütze, war falsch (os.Root folgt Verknüpfungen in der letzten Komponente) – Kommentare berichtigt. `sshReadAuth` lehnt Verknüpfung/FIFO/Gerät per `Lstat` ab, öffnet dann und vergleicht Gerät/Inode mit dem Handle (`os.SameFile`, sonst 409). `sshWriteFile` vergleicht vor dem Umbenennen Größe, Zeit und Inode; die Datei des eigenen Schreibens wird nie fälschlich als „geändert“ gewertet, weil jede Aktion neu liest.
- K-B: Öffnen mit `O_NONBLOCK` plus Regulärdatei-Prüfung vorher und am Handle; ein FIFO hängt nie unter der Sperre `sshKeyMu`.
- K-C: Der Agent meldet bei „schon vorhanden“, ob die Zeile die PDH-Kennzeichnung trägt (`managed`). Ohne Kennzeichnung merkt das PDH den Schlüssel nicht, zeigt keine „Abweichung“ und sagt, dass die Einschränkung auf den Tunnel nicht gesetzt ist.
- K-E: Im Verbund steht in der Karte „gilt nur für den Server, auf dem er eingetragen wird“ und an beiden Formularen der Hinweis zum erneuten Übernehmen nach einem Rollentausch.
- K-D: lag mir nur als Kennung vor und ist hier als Grenze vermerkt, nicht eigens umgesetzt.
- Tests: Linux-Tests (`ssh_key_linux_test.go`, Build-Tag linux): `.ssh` anlegen, untergeschobene Verknüpfung, FIFO, Verknüpfung als authorized_keys; die Agent-Tests liefen komplett in `golang:1.27.4` unter Linux (nicht root, Symlink-Fälle nicht übersprungen). Ein echter Wettlauf zwischen `mkdirat` und Austausch lässt sich nicht deterministisch nachstellen; geprüft ist die Ablehnung einer schon vorhandenen Verknüpfung und der Code-Pfad der Deskriptor-Prüfung.

## Grenzen
- Im Verbund gilt der Schlüssel nur auf dem beschriebenen Server (nach Rollentausch erneut übernehmen).
- Privater Schlüssel ohne Passphrase (Hinweis `ssh-keygen -p`).
- Kein Dateisperre gegen gleichzeitiges `ssh-copy-id`; SELinux nicht behandelt; Docker-Modus „nicht verfügbar“.
- Symlink-Test im Agenten wird unter Windows übersprungen (Linux ausführen).
- Übersetzungen mk/ro/tr nicht von Muttersprachlern geprüft.
- Alter Agent: 404, Karte meldet „Update-Agent zu alt“.

## Tests
`go vet ./...` sauber; `go test ./internal/web` (Help, Changelog, I18n, UI-Wächter, SSH, Gate) grün; `go test ./cmd/update-agent -run SSH` grün. Der volle Agent-Lauf scheitert unter Windows an Shell-Skripttests (nur in Git Bash lauffähig, Bestand).

## Nachprüfung 3 (Opus: Freigabe mit Auflage W1)

- W1: Karte und Handbuch nennen wörtlich „Entfernen wirkt nur auf diesem Server …“ (Verbund); am Spiegel zusätzlich Warnung „Rollen tauschen oder am Server direkt in ~/.ssh/authorized_keys löschen“ (`MirrorWarn`, nur bei PDH-Schlüssel und Recht); kein neuer Schreibweg am Spiegel; Test `TestSSHKeyMirrorWarnsAboutManagedKey`.
- K1: Texte ehrlich – `from=` bindet an Loopback (jeder Prozess auf dem Server), nicht nur Cloudflare; Karte, Haken, Handbuch, Änderungsprotokoll, Übersetzungen (en/mk/ro/tr, nicht von Muttersprachlern geprüft).
- K2: Agent setzt immer `no-agent-forwarding,no-X11-forwarding`; eigene Zeilen = Marker plus nur diese Optionen.
- K3: Privater Schlüssel versteckt (`hidden`) bis „Anzeigen“; nach Download wieder verborgen.
- K4: Nlink-Prüfungen entfernt (btrfs); Verzeichnis: Besitzer = euid, leer, Inode-Vergleich.
- K5: `sshBackup` liest höchstens 1000 Einträge.
- K6: Handbuch-Satz zu Anzeigen/Verbergen und Optionen ergänzt.
- K7: Tests `TestSSHKeyAgentLogNeverHasPrivatePart` (Agent), `TestSSHKeyWebLogNeverHasPrivatePart` (Web).
