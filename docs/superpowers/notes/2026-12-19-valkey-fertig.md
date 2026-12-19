# Valkey vollenden (0.82.293) – Stand und Folgepunkte

Stand 19.12.2026. Entwurf: `docs/superpowers/specs/2026-12-19-valkey-zwischenspeicher-design.md` (Abschnitt 9 = Entscheidungen des Anwenders).

## Gebaut

1. **Leeren nach Wiederherstellung und Update.**
   - Update: Jeder Start des PDH (`Manager.Configure`) und jede Neueinrichtung vergibt einen neuen, zufälligen Läufer-Namensraum
     (`pdh:v1:<Installation>:<Läufer>:<Bereich>:<Token>:…`). Alte Einträge werden nie wieder gelesen; sie verfallen nach höchstens 5 s.
   - Wiederherstellung: `cacheAfterRestore` (`cache_valkey.go`, aufgerufen in `backup.go` nach `restoreDatabase`, auch bei Fehler)
     leert alle Bereiche und erzwingt das neue Einlesen der Einstellungen (die Sicherung bringt ihre eigenen mit).
   - Es wird nur der eigene Bereich entwertet; fremde Schlüssel eines gemeinsamen Valkey werden nie angefasst (kein FLUSH).
   - Token-Schlüssel (`…:g:<Bereich>`) bekommen `EX 7200`, damit frühere Läufe nichts Bleibendes hinterlassen.
2. **/health:** Das Feld `valkey` ist `cache.Default().HealthWord()` – genau „aus“, „ok“ oder „gestört“, ohne Netzzugriff. Von außen und über
   Cloudflare gibt `/health` ohnehin nur `status`/`service` (`HealthDetailAllowed`). Neuer Test `TestHealthWordNeverLeaksTarget`.
3. **Kopierte Datenbank / mehrere Systeme an einem Valkey:** Der Läufer-Namensraum trennt jeden Prozess; eine Kopie mit gleicher
   Installationskennung liest und entwertet nichts vom Original (`TestCopiedInstallationSharesNothingWithOriginal`). Zusätzlich entfernt
   „Als Testkopie wiederherstellen“ `cache.config` (Adresse, Kennung, Kennwort) aus der Kopie (`testCopyStatements`).
   Folge: Ein „Leeren“ wirkt nur am eigenen Server (so steht es auch auf der Karte).
4. **Handbuch, Änderungsprotokoll, VERSION 0.82.293.** Debian 13 (Valkey 8.1.1; vom Anwender am 19.12.2026 auf 10.10.0.202 erfolgreich
   installiert) und Ubuntu 26.04 sind als belegt vermerkt.

## Verbraucher: bewusst keiner gebaut

Untersucht: `lab_import_cache.go` (Import-Vorschau), `gauges_draft.go` (Messmittel-Entwurf), weitere `sync.Map`/TTL-Speicher in `internal/web`.
Begründung gegen einen Verbraucher:

- Höchste Lebensdauer im Cache ist `MaxTTL` = 5 s (Sicherheitsgrenze); die Kandidaten halten 15–30 Minuten. Eine Anhebung würde die
  Dauerregel „kurze Abschriften, Datenbank maßgeblich“ aufweichen.
- Jeder Server hat seinen eigenen Valkey (Entscheidung 19.12.2026): Es gibt keinen gemeinsamen Speicher über den Rollentausch hinweg. Der
  einzige Gewinn wäre das Überleben eines PDH-Neustarts – und genau nach Update/Wiederherstellung wird der Zwischenspeicher gewollt geleert.
- `lab_import_cache`: bis 4 MiB je Tabelle (Wert-Grenze des Clients 64 KB) und atomares `take`/`restore` mit „schon übernommen“ – ein
  gemeinsamer Speicher bräuchte eine eigene Sperre; Ausfall von Valkey dürfte das Übernehmen nicht doppelt zulassen.
- Übrige Kandidaten sind Rechte-, Sitzungs- oder Freigabe-Zustände (`adminHomeGrants`, `session_revoke`, Bildschirmschoner-Pässe,
  `security.go`-Cache) und damit durch die Dauerregel ausgeschlossen (`TestNoPermissionDecisionsInCache`).

Neuer Verbraucher erst, wenn ein gemessener Gewinn belegt ist (Lasttest 25–40 Benutzer) und der Ausfall von Valkey folgenlos bleibt.

## Folgepunkte (nicht gebaut)

- TLS-Gegenstelle mit echtem externem Valkey prüfen (Zertifikatsprüfung, Kennwort-/ACL-Weg).
- Socket-Zugriff des Benutzers `pdh` nach PDH-Neustart auf einem echten Ubuntu 26.04 prüfen (Debian 13 ist belegt).
- `apt-cache policy valkey-server` auf 10.10.0.14/.17 (Testverbund; Server waren am 19.12.2026 aus), Installation dort und Browserabnahme der Karte.
- Chat-Verteilung per Pub/Sub als eigenes Paket (Chat läuft heute je Server im Speicher).
- Schutz von `/health` bleibt wie beschrieben; sollte der Anwender das Feld auch intern verbergen wollen, ist es ein Einzeiler in `cmd/server/main.go`.
- Läufer-Namensraum: Folge ist, dass zwei Prozesse (z. B. beide Verbundserver an einem gemeinsamen externen Valkey) nie Einträge teilen.
  Gewollt (jeder Server eigener Zwischenspeicher); falls später ein gemeinsamer Speicher gewünscht ist, braucht er ein eigenes Konzept.
