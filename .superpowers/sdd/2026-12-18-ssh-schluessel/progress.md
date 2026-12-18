# SSH-Schlüssel (0.82.250)

Auftrag (Anwender 18.12.2026): Schlüsselerstellung und Übernahme im SSH-Zugang über Cloudflare, Schlüssel mit Adminrechten anzeigen.

## Gebaut
- Update-Agent (`cmd/update-agent/ssh_key_api.go`): `/v1/ssh/key`, `generate`, `adopt`, `remove`. Schreibt nur ins Dienstkonto (`termAccountFor`, nie root), nur systemd, `os.Root` gegen Symlinks, Besitzer- und Rechteprüfung, temporäre Datei 0600 + Rename, Sicherung `authorized_keys.pdh-bak-<Zeit>` (letzte 5), vorhandene Zeilen bleiben, idempotent (Fingerabdruck über alle Zeilen).
- Prüfung der öffentlichen Zeile: eine Zeile, keine Optionen/Befehle, erlaubte Arten (ed25519, ecdsa, rsa >= 3072, sk-*), keine Zertifikate/DSA, <= 4096 Byte; die Zeile wird neu aufgebaut mit Marke `pdh-ssh-key`. Nie in eine Shell.
- Entfernen nur für Zeilen mit Marke und passendem Fingerabdruck.
- Web (`internal/web/ssh_key.go`, Karte `ssh_card.gohtml`, `pdh-ssh.js`): Zustand kein Schlüssel / übernommen / abweichend / nicht verfügbar; Anzeige von öffentlichem Schlüssel und Fingerabdruck nur mit `system.ssh` und `system.cloudflare` überall; Schreibwege mit Kennwortabfrage, gesperrt am Spiegel und in der Wartung; Gate-Regel in `perm_gate.go`.
- Keine Migration, kein neues Recht.

## Entscheidung privater Schlüssel
Der Browser-Client des Admins braucht einen privaten Schlüssel; deshalb gibt es das Erzeugen. Der private Teil existiert nur in der einen Antwort (`no-store`, `hx-history=false`), wird nirgends gespeichert oder protokolliert, nach der Antwort genullt, in der Karte nach 5 Minuten bzw. beim Verlassen entfernt, mit Download. Bevorzugt ist die Übernahme eines eigenen öffentlichen Schlüssels, dann sieht der Server nie einen privaten.

## Grenzen
- Im Verbund gilt der Schlüssel nur auf dem beschriebenen Server (nach Rollentausch erneut übernehmen).
- Privater Schlüssel ohne Passphrase (Hinweis `ssh-keygen -p`).
- Kein Dateisperre gegen gleichzeitiges `ssh-copy-id`; SELinux nicht behandelt; Docker-Modus „nicht verfügbar“.
- Symlink-Test im Agenten wird unter Windows übersprungen (Linux ausführen).
- Übersetzungen mk/ro/tr nicht von Muttersprachlern geprüft.
- Alter Agent: 404, Karte meldet „Update-Agent zu alt“.

## Tests
`go vet ./...` sauber; `go test ./internal/web` (Help, Changelog, I18n, UI-Wächter, SSH, Gate) grün; `go test ./cmd/update-agent -run SSH` grün. Der volle Agent-Lauf scheitert unter Windows an Shell-Skripttests (nur in Git Bash lauffähig, Bestand).
