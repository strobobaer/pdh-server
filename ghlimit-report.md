# Bericht: GitHub-Abfragegrenze (0.82.123), Branch fix/github-abfragegrenze

Commits: 078f0264 (install_update.sh), 217a2cec (update-agent cloudflared), baaeafce (web, Version, Handbuch).
Tests: go build, go vet (web, update-agent) ok; go test ./cmd/update-agent ok; go test ./internal/web nur gezielt (GitHub|Limit|Changelog|Help|Update) ok, voller Lauf nicht abgewartet.

## Nachtrag Korrekturrunde
G1 Mutex githubCheckMu plus Löschen der Sperre nur bei unverändertem Wert; G2 cloudflared Sperre 1 min bis 2 h; G3 frisches Zeitbudget, Hinweis nach checkGitHubVersion (gibt bool), Schreibfehler der Sperre protokolliert; G4 späterer Zeitpunkt aus Reset und Retry-After; G5 sekundäre Grenze eigener Text, 1 min ohne Retry-After; G6 Aufrunden. itoa64/formatInt-Doppelung entfernt. Während der Sperre läuft von Hand die raw-Prüfung (VERSION) weiter, die automatische Prüfung bleibt ganz still. Tests: neue Tests im web und update-agent, go vet ok.

## Nachtrag Runde 3
H1 403 ohne Retry-After mit Rest-Kontingent nur bei Text 'secondary rate limit' (Web und cloudflared), sonst alt; H2 Zeitbudget je Schritt (Sperre speichern, VERSION, CHANGELOG, Speichern, Hinweis); H3 Speicherfehler der Version werden protokolliert, 'trotzdem geprüft' nur bei gelungenem Speichern (kein Test, da memSettings nicht scheitern kann); H4 Art der Sperre in update_github_retry_kind, githubBlocked stellt Text wieder her (Test TestGitHubBlockedKeepsKind).
