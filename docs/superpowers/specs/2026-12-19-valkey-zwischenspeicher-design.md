# Valkey als optionaler gemeinsamer Zwischenspeicher (Entwurf)

Stand 19.12.2026, Branch `entwurf/valkey` ab `main` 0.82.283. Nur Entwurf, nichts gebaut, nichts ausgeführt.
Entscheidung des Anwenders (19.12.2026): **Valkey** (nicht Redis) als **optionaler** gemeinsamer Zwischenspeicher,
„kleine Fassung“, **immer mit Rückfall auf die Datenbank**; Installation **über die Aktivierung** in der Oberfläche;
offene Frage des Anwenders: „Kann dort auch ein Cluster gebildet werden?“ (Antwort in Abschnitt 3).
Was ich nicht im Code belegen konnte, steht als „zu prüfen“.

## 1. Ziel und Abgrenzung

**Ziel:** Im Verbund (zwei Server) sollen Zwischenspeicher und Zähler, die heute je Server im Arbeitsspeicher liegen, für beide Server
gleich sein – dann gilt z. B. eine Freigabe oder ein Fehlversuch auch nach einem Rollentausch. Einzelserver (10.10.0.202) brauchen
das nicht; das PDH läuft ohne Valkey unverändert weiter.

**Was Valkey nicht ist:** keine Datenhaltung. Alles Dauerhafte bleibt in PostgreSQL. **Rechte, Freigaben und Sicherheitsdaten bleiben
maßgeblich in der Datenbank**; Valkey hält nur Abschriften mit Ablaufzeit und Zähler, die jederzeit neu aus der Datenbank entstehen können.
Keine Sicherung nötig (Abschnitt 4).

### Bestandsaufnahme der Zwischenspeicher (am Code gelesen, `internal/web`)

| Stelle | Datei | Zweck | Dauer | Sicherheitsrelevant | Empfehlung |
|---|---|---|---|---|---|
| Freigaben der Abteilungsgrenze | `admin_home.go` (`adminHomeGrants`, `adminHomeModeCache`) | Administrator hat Fremdabteilung per Kennwort freigeschaltet | Freigabe 15 min (`adminHomeTTL`), Modus-Schalter wenige s | **ja** | **umstellen** (nach Rollentausch sonst erneut Kennwort); Schalter selbst weiter aus Datenbank |
| Datei-Sicht | `uploads_sight.go` (`uploadSightCached`) | Sicht einer Person auf Anhänge | 30 s je Server | **ja** | **umstellen**, Schlüssel enthält Person+Art+Datensatz |
| Netzerkennung innen/außen | `auth_nets.go` (`authNetsTTL`) | Welche Netze zählen als „innen“, Karten erlaubt | 30 s (Fehler 2 s) | **ja** | **umstellen**, Fehlerfall = „außen“ (wie heute) |
| Anmeldebremse | `auth_throttle.go` (`throttleStore`: `dbThrottle`, `memThrottle`) | Fehlversuche je Absender/Name | Fenster laut Code | **ja** | **im Bestand lassen**: Der aktive Server nutzt schon die Datenbank (`dbThrottle`), nur der Spiegel den Speicher. Valkey brächte hier nichts (Frage 5) |
| Schnappschuss Sicht Bau | `construction_sight.go` | Sicht auf Anlagen im Bau | 30 s | ja | im Speicher lassen (Version 1; Schnittstelle vorsehen) |
| Live-Zeitstempel | `live_stamp.go` | höchstens 1 Abfrage je 3 s je Server | 3 s | nein | im Speicher lassen |
| Gerätekennung / Verzeichnis | `device_identity.go`, `app_auth.go` (`appDeviceCache`) | Geräte-Zuordnung | 30–60 s | ja (Geräte-Anmeldung) | im Speicher lassen; später prüfen |
| Datennetz-Prüfung, Netzvorschläge, Symbol-CSS, Dienstprüfung Terminals | `datanet_check.go`, `network_suggest_web.go`, `iconcss.go`, `kiosk_terminals.go` | Rechen-/Prüfergebnisse | 5 s – 5 min | nein | im Speicher lassen (dürfen je Server verschieden sein) |
| Chat-Verteilung | `chat_hub.go` (`chatHub`, Kanäle je Browserverbindung) | Live-Meldungen an offene Seiten | – | nein | **Version 2 (optional)**: Veröffentlichen/Abonnieren (Pub/Sub), damit Meldungen den anderen Server erreichen. Nicht in der kleinen Fassung |
| Sonstige (`lab_import_cache.go`, `gauges_draft.go`, Dashboard-Besuche, Kennwort-Rücksetzung) | verschiedene | Entwürfe/Hilfsdaten | 15–30 min | z. T. | zu prüfen, nicht Teil der kleinen Fassung |

**Kleine Fassung = die drei Stellen „umstellen“** (Freigaben der Abteilungsgrenze, Datei-Sicht, Netzerkennung). Die Liste ist aus `grep` auf
Zwischenspeicher-Muster gewonnen, kann Lücken haben (zu prüfen vor dem Bau: vollständige Suche, `git grep` nach `sync.Map`, `*TTL`, `time.Now().Add`).

## 2. Verhalten bei Ausfall (Grundsatz)

- **Sicherheits-Zwischenspeicher sind fail-closed:** Ist Valkey nicht erreichbar, wird **nichts durchgelassen, was nicht in der Datenbank geprüft wurde**.
  Konkret: Cache-Fehler = „kein Treffer“ → die Stelle fragt die Datenbank (wie ohne Valkey) und lässt im Zweifel zu *nicht* zu.
  Ein „Ja“ kommt nie aus einem Fehlerpfad. Beispiel Freigabe der Abteilungsgrenze: Valkey weg = Person muss Kennwort neu eingeben (lästig, nie unsicherer).
- Sonstige Zwischenspeicher: Rückfall auf den Speicher des Servers (wie heute).
- Kurze Aussetzer: Verbindungsfehler öffnen eine Sperre von wenigen Sekunden („Schutzschalter“), in der nicht bei jeder Anfrage neu verbunden wird;
  die Anfragen laufen derweil über den Rückfall. Kein Warten über ~50 ms je Zugriff (Zeitgrenze, Wert zu messen).
- **Rollentausch (Verbund):** Primär folgt der PDH-Rolle (Abschnitt 3). In der Umschaltzeit sind die Schlüssel kurz nicht schreibbar → Rückfall auf Datenbank.
- **Split-Brain:** Valkey-Primär wird nur dort betrieben, wo `pdh-ha` Rolle „aktiv“ meldet (`internal/ha/types.go`: `aktiv`, `passiv`, `abgeschaltet`, `wiedereingliederung`, `zeuge`).
  Ein „abgeschaltet“er Knoten (Fencing) betreibt keinen Primär. Selbst bei doppeltem Primär ist der Schaden begrenzt: Alles Maßgebliche liegt in der Datenbank,
  Abschriften laufen binnen ≤ 15 min ab; Entwertungszähler (Abschnitt 5) gehören mit in die Datenbank, nicht nur in Valkey.

## 3. Betriebsmodelle und die Cluster-Frage

Kurz erklärt (Anwendersprache):

- **Replikation:** ein Hauptspeicher („Primär“), ein oder mehrere Kopien („Replikat“), die mitlaufen. Fällt der Primär aus, **übernimmt nichts von selbst**.
- **Sentinel:** zusätzliche Wächterprogramme (mind. 3), die einen Ausfall bemerken und selbst ein Replikat zum neuen Primär machen. Nützlich, wenn nichts anderes die Rolle entscheidet.
- **Cluster:** verteilt die Daten **in Teilen auf mehrere Primärknoten** (Sharding), mind. 3 Primärknoten (praktisch 6 mit Replikaten). Gedacht für Datenmengen/Last,
  die ein Rechner nicht schafft. Die Mengen hier (Hunderte Schlüssel, 25–40 Benutzer) passen in wenige Megabyte.

**Antwort auf die Frage: Ja, Valkey kann einen Cluster bilden – das PDH sollte es nicht tun.** Er bräuchte mindestens drei Primärknoten (wir haben zwei Server plus Zeuge),
brächte keinen Nutzen für diese Größe, erschwert Mehrschlüsselbefehle und ist mit Rollentausch durch `pdh-ha` schwer vereinbar. **Empfehlung: kein Cluster-Modus, kein Sentinel.**

### Modelle

| Modell | Beschreibung | Empfehlung |
|---|---|---|
| (a) **Einzelserver** | gar kein Valkey **oder** lokaler Valkey (nur `127.0.0.1`/Unix-Socket, Kennwort) | Standard: **keiner** (kein Nutzen ohne zweiten Server); lokal möglich, wenn später ein Verbund folgt |
| (b) **Verbund** (Server A, B, Zeuge) | Valkey-Primär läuft **dort, wo `pdh-ha` „aktiv“ meldet**; der Spiegel betreibt ein **Replikat** davon. `pdh-ha` schaltet beim Rollentausch um (Replikat → Primär, alter Primär → Replikat). **Kein Sentinel**, kein Cluster. **Der Zeuge hält keinen Valkey** (er entscheidet nur über Rollen, `Kind "witness"`). | **Empfohlen.** Zu prüfen: Wie `pdh-ha` einen zusätzlichen Dienst mitschaltet (heute schaltet es PostgreSQL und Spiegelung; ein Haken „Hilfsdienst“ ist neu) |
| (c) **Extern** (vom Betreiber gestellter Valkey/Redis-kompatibler Dienst) | Adresse, Port, TLS, Kennwort/Benutzer in den Einstellungen; das PDH installiert nichts | **Kann von Anfang an dabei sein** (nur Verbindung, kleiner Mehraufwand; Frage 7). Die Hochverfügbarkeit liegt dann beim Betreiber |

Warum der Primär der PDH-Rolle folgt: Genau ein Programm entscheidet über „wer ist aktiv“ (`pdh-ha`). Ein zweiter Entscheider (Sentinel) könnte anderer Meinung sein als das PDH.

## 4. Aktivierung und Installation

**Einreihung in den Bestand** (am Code gelesen): Optionale Dienste sind unterschiedlich eingebunden – Grafana per Skript `scripts/install-grafana.sh`
(läuft laut Kopfkommentar als Docker-Container, nur lokal), code-server `scripts/install-code-server.sh`, der eingebaute MQTT-Broker (`internal/core/mqttbroker`),
Firewall-Ports über den Update-Agenten (`POST /v1/firewall/ports`, `cmd/update-agent/firewall.go`, ufw), Ausfallschutz über `POST /v1/ha/install` (`cmd/update-agent/ha.go`,
„Installationslauf nur im Speicher, immer nur einer“), Verbund-Update über `pdh-ha`. **Valkey reiht sich beim Muster `/v1/ha/install` ein**: Das PDH stößt per Knopf einen Auftrag am
Update-Agenten an, der Agent (läuft als Dienst mit Rechten) installiert und meldet den Verlauf.

**Wichtig – Dauerregel „Produktion = systemd, Docker nur Testsystem“ (Erinnerung des Anwenders):** Valkey läuft in Produktion als **systemd-Dienst** (Paket oder
Binärdatei), nicht als Docker-Container; Docker nur im Testsystem/Entwicklung. (Grafana nutzt laut Skript Docker – dieser Widerspruch ist nicht Teil dieses Entwurfs.)

### Ablauf in der Oberfläche

1. Verwaltung → Core-Einstellungen (Ort zu prüfen; sinnvoll neben den Karten „Update“ und „Ausfallschutz“), neue Karte **„Zwischenspeicher (Valkey)“** mit Zustand
   *nicht eingerichtet / läuft (Primär | Replikat) / gestört / extern*.
2. Knopf **„Valkey installieren und aktivieren“** (nur sichtbar, wenn der Update-Agent erreichbar ist und das System Debian/Ubuntu ist; im Docker-Testsystem ausgeblendet).
   Im Verbund: ein Knopf, der **beide Server** nacheinander einrichtet (Spiegel zuerst, dann aktiv – wie bei Betriebssystem-Updates), Zeuge bleibt außen vor.
3. Verlauf mit Meldungen im Fenster (wie Ausfallschutz-Installation), danach Prüfung („schreiben/lesen/ablaufen lassen“) und erst dann Schalter „PDH nutzt Valkey“ = an.
4. Karte „Abschalten“: Schalter aus = sofort Rückfall auf Datenbank/Speicher (wirkt binnen Sekunden, ohne Neustart); „Deinstallieren“ getrennt, mit Rückfrage.

### Was der Agent einrichtet

- **Bezug des Programms – offene Frage (Frage 5):** Ob `valkey-server` in den Paketquellen der eingesetzten Ubuntu-/Debian-Version liegt, **habe ich nicht geprüft** (zu prüfen auf 10.10.0.14/.17/.202:
  `apt-cache policy valkey-server`). Alternativen: Paket des Betriebssystems (einfach, Updates über `pdh-os-update`), oder gebaut/geladene Binärdatei mit Prüfsumme und Signatur
  (mehr Pflege). Lizenz von Valkey: BSD-3-Clause (zu bestätigen im Quelltext der gewählten Version).
- systemd-Einheit `valkey-pdh.service` mit eigenem Benutzer, ohne Anmelderecht; `bind 127.0.0.1` bzw. im Verbund zusätzlich nur die Verbundadresse des Servers (nicht die gemeinsame Adresse);
  `protected-mode yes`; `requirepass` bzw. ACL-Benutzer `pdh` mit nur den nötigen Befehlen (kein `FLUSHALL`, `CONFIG`, `DEBUG`, `KEYS`); zufälliges Kennwort, abgelegt wie andere Geheimnisse
  (`envfile`, nie im Protokoll).
- **Verbund:** TLS zwischen Primär und Replikat und für das PDH → Zertifikate (zu prüfen: wiederverwendbar aus den Spiegel-Zertifikaten `mirror_certs`) – oder, wenn das PDH und Valkey stets auf
  demselben Server sprechen und nur die Replikation das Netz quert: TLS nur dafür. Firewall: Port (Vorschlag 6379) **nur zwischen den beiden Servern** über `cmd/update-agent/firewall.go` erweitern.
- Persistenz **aus** (`appendonly no`, `save ""`): Reiner Zwischenspeicher, **keine Sicherung nötig**, wird in der Sicherung ausgelassen. Speichergrenze (`maxmemory` z. B. 64 MB, Verdrängung `allkeys-lru`).
- Update: über den Paketweg (`pdh-os-update`) bzw. den Update-Agenten; Neustart von Valkey ist harmlos (Rückfall). Zustand in `/health` (Feld „valkey“: aus / ok / gestört, Rolle, Verzögerung) und auf der Karte.

### Recht

- Einrichten/Abschalten: **`system.server_config`** (wie die Server-Adresse; Administrator-Rolle zusätzlich) – kein neues Recht nötig, weil es eine Servereinstellung ist. Kein neuer Bereich, daher keine
  neue `.admin`-/`bereich.*`-Pflicht (zu prüfen: `perm_gate.go` `gateRules` für die neuen POST-Routen, `hasPerm`/`canServerConfig`).
- Anzeige des Zustands lesend: wer die Core-Einstellungen sieht. Falls ein neues Recht doch gewünscht wird (z. B. `system.cache_admin`), Einordnung in `internal/core/rbac/hierarchy.go`
  (Tätigkeitsrecht → Leserecht) und Migration (Nummer gegen `origin/main` prüfen) – Empfehlung: nicht (Frage 6).

## 5. Go-Seite

- **Schnittstelle `Cache`** (neues Paket, z. B. `internal/core/cache`): `Get(ctx, Schlüssel)`, `Set(ctx, Schlüssel, Wert, Dauer)`, `Del`, `Gen(Bereich)` (Generationszähler). Implementierungen:
  `memCache` (Bestand, je Server), `valkeyCache`, `fallbackCache` (Valkey, bei Fehler Speicher/Datenbank – mit Schutzschalter und Zeitgrenze). Aufrufer kennen nur die Schnittstelle;
  `throttleStore` (`auth_throttle.go`) ist das vorhandene Vorbild für diesen Aufbau.
- **Client:** Empfehlung **`github.com/valkey-io/valkey-go`** (offizieller Client des Valkey-Projekts, Lizenz Apache-2.0 laut Projektseite – **zu prüfen** beim Aufnehmen in `go.mod`), Alternative
  `go-redis/v9` (BSD-2-Clause, Valkey-kompatibel). Begründung: gleiche Herkunft wie der Server, aktive Pflege, Pipelining. Aufnahme nach der Regel „immer aktuell“ (neueste Version, `go mod tidy`,
  Lizenzprüfung, Anbieter-Sicht `go.sum`).
- **Schlüsselnamen:** `pdh:v1:<Mandant/Installationskennung>:<Bereich>:<Person|Datensatz>…` – Version `v1` im Namen (Formatwechsel = neue Schlüssel, alte laufen ab), Installationskennung, damit
  zwei PDH-Systeme an einem externen Valkey sich nicht berühren. Werte kurz, als JSON/Zahl; nie Kennwörter oder Dateiinhalte.
- **Ablauf und Entwertung:** Jeder Eintrag hat Ablaufzeit (kleiner oder gleich dem heutigen TTL). Änderungen, die eine Sicht beeinflussen (Rolle, Abteilung, Recht entzogen), erhöhen einen
  **Generationszähler** je Bereich **nach dem Commit** der Datenbankänderung (nie davor – sonst liest ein Parallelzugriff den alten Stand und schreibt ihn zurück). Der Zähler steht **auch in der Datenbank**
  (Quelle der Wahrheit), Valkey spiegelt ihn nur; Einträge tragen die Generation, bei Abweichung gelten sie als ungültig. So bleibt die Entwertung auch bei Valkey-Ausfall und Rückkehr richtig.
- **Tests:** Einheitstests mit Fake; Integrationstest gegen echten Valkey (Docker, zufälliger Port, danach entfernen – nur Testsystem); Ausfallsimulation (Verbindung kappen, Zeitüberschreitung,
  langsame Antwort, Rollentausch); Test, dass **kein** Fehlerpfad ein „erlaubt“ liefert (Tabelle je umgestellter Stelle); Wächter: kein direkter `valkey-go`-Aufruf außerhalb des Pakets.
- **Leistung:** vorher/nachher messen (Anfragen je Sekunde und 95. Perzentil für Seiten mit Datei-Sicht und Abteilungsgrenze; Lasttest 25–40 Benutzer, siehe Merkliste „Lasttest“) –
  die Umstellung ist nur gerechtfertigt, wenn sie nicht langsamer ist als der Speicher mit 30-s-Fenster. Erwartung: ein Zugriff im lokalen Netz < 1 ms, aber das ist **zu messen**.
  Gegebenenfalls kleiner zweiter Speicher von 1–2 s im Prozess vor Valkey.

## 6. Sicherheit, Handbuch, Rest

- **Sicherheit:** Valkey nie im Netz offen, immer Kennwort/ACL, `protected-mode`, Firewall nur Partner; Kennwort im PDH nur verschlüsselt/aus der Umgebungsdatei, Maskierung im Protokoll;
  Befehle begrenzt (ACL). Verwaltungsaufrufe (Installieren/Abschalten) im Server-Protokoll mit Benutzer. Kein Schlüssel enthält Klartext von Personen- oder Dateinamen (Personen-ID, Hash).
  Eintrag in `CHANGELOG.md` unter `### Sicherheit` und `### Neu`.
- **Handbuch:** neues Abschnitt im Kapitel „Administration“ bzw. „Ausfallschutz“ (`web/templates/help.gohtml`): Wofür, wann sinnvoll (nur Verbund), wie aktivieren, wie abschalten, was bei Störung passiert;
  Skizze (`help_figures.gohtml`) mit Primär/Replikat. Befehle zum Prüfen an der Konsole vollständig ausgeschrieben (Rechner, erwartetes Ergebnis).
- **Übersetzungen**, beide Rahmen, Fiori/Fluent, hell/dunkel, 320–1366 px (Karte ist Formular/Statusanzeige), Tokens statt fester Farben (`TestColorLiteralsRatchet`), kein Inline-Skript über Budget.
- **Browserprüfung** am Testverbund (`10.10.0.15:8090`, Prüfkonto `abnahme-abgleich`, danach sperren): Einrichten, Rollentausch, Abschalten, Ausfall von Valkey (Dienst anhalten) – Seiten bleiben
  benutzbar, Freigabe verlangt Kennwort erneut. **Nie 10.10.0.202 ohne Anwender und Sicherung.**
- **Version:** nächste Korrekturversion nach den dann gemergten Paketen (nicht 0.90.0); `VERSION`/`CHANGELOG.md` gleichzeitig.
- **Reihenfolge:** Bau **erst nach dem Merge der Pakete 0.82.284–0.82.287** (gleiche Dateien: `internal/web`, Core-Einstellungen, Update-Agent). Vor dem Merge `origin/main` prüfen
  (Dopplungen, Migrationsnummern).
- **Aufwand (Schätzung, nicht gemessen):**

| Teil | Inhalt | Aufwand |
|---|---|---|
| A | Kleine Fassung: Schnittstelle `Cache`, Valkey-Client, drei Stellen umstellen, Rückfall/Schutzschalter, Tests, Handbuch, Änderungsprotokoll, Prüfrunden – **ohne** Installation, mit externem/„von Hand“ Valkey | ca. 1 Arbeitstag Bau + Prüfrunden |
| B | Aktivierung/Installation durch den Update-Agenten (Karte, Verlauf, systemd, Firewall, Zustand in `/health`), Einzelserver | 1–1,5 Tage |
| C | Verbundbetrieb: Primär folgt `pdh-ha`, Replikat, TLS, Rollentausch-Tests, Abnahme am Testverbund | 1–2 Tage zusätzlich |

## 7. Offene Prüfpunkte (nicht belegt)

- Verfügbarkeit/Version von `valkey-server` in den Paketquellen der eingesetzten Systeme; Pakete von Valkey selbst oder Eigenbau.
- Wie `pdh-ha` einen Hilfsdienst mitschalten kann (Haken beim Rollentausch) und wie der Agent beide Knoten nacheinander einrichtet.
- Ob die Spiegel-Zertifikate für TLS-Replikation taugen.
- Vollständigkeit der Liste der Zwischenspeicher (Abschnitt 1); Zeitgrenze und Schutzschalter-Werte (Messung).
- Lizenz des Clients (Apache-2.0/BSD) beim Aufnehmen in `go.mod` prüfen.
- Ort der Karte (Core-Einstellungen oder eigene Seite unter Verwaltung) und Gate-Regeln der neuen Routen.

## 8. Fragen an den Anwender (mit Empfehlung)

1. **Verbundmodell:** Primär folgt der PDH-Rolle (aktiver Server = Primär, Spiegel = Replikat), kein Sentinel? Empfehlung: **Ja.**
2. **Zeuge ohne Valkey?** Empfehlung: **Ja** (er entscheidet nur über Rollen).
3. **Cluster-Modus?** (Antwort auf Ihre Frage: technisch möglich, hier unnötig.) Empfehlung: **Nein**, später nur bei echtem Bedarf neu entscheiden.
4. **Umfang der kleinen Fassung:** Freigaben der Abteilungsgrenze, Datei-Sicht, Netzerkennung umstellen; Anmeldebremse, Live-Verteilung (Chat) und übrige Zwischenspeicher **nicht**
   (Anmeldebremse nutzt auf dem aktiven Server schon die Datenbank). Empfehlung: **Ja**, Chat-Verteilung als eigenes späteres Paket.
5. **Installation/Quelle:** Valkey aus den **Paketquellen des Betriebssystems** (Updates über `pdh-os-update`), nur wenn dort vorhanden; sonst das Programm von der Valkey-Webseite mit Prüfsumme?
   Empfehlung: **Betriebssystem-Paket**, vorher am Testverbund mit `apt-cache policy valkey-server` prüfen (ich habe es nicht geprüft). Dazu: Produktion als **systemd-Dienst**, kein Docker. Einverstanden?
6. **Recht:** bei `system.server_config` (Administrator) bleiben, kein neues Recht? Empfehlung: **Ja.**
7. **Externer Valkey** (vom Betreiber gestellt, nur Verbindungsdaten) von Anfang an mit unterstützen? Empfehlung: **Ja** (kleiner Mehraufwand; Teil A läuft damit auch ohne Installationsknopf).
8. **Reihenfolge:** A zuerst mit externem/manuellem Valkey am Testverbund, dann B (Installationsknopf), dann C (Verbundbetrieb)? Empfehlung: **Ja**, getrennt nummerierte Korrekturversionen, Bau
   erst nach 0.82.287; 10.10.0.202 bleibt **ohne** Valkey.

## 9. Antworten des Anwenders

Bestätigt am 19.12.2026 („Passt“, „Entwurf passt“), mit folgenden Änderungen und Festlegungen:

1. **Verbundmodell (geändert gegenüber Abschnitt 8, Frage 1):** Jeder Server betreibt einen **eigenen, unabhängigen Valkey**
   – keine Replikation, kein Sentinel, keine Kopplung an die Rolle des Ausfallschutzes. Beide laufen gleichberechtigt.
   Beim Rollentausch füllt sich der Zwischenspeicher des neuen aktiven Servers aus der Datenbank neu (Datenbank bleibt maßgeblich).
2. Zeuge ohne Valkey: **Ja.**
3. Cluster-Modus: **Nein.**
4. Umfang der kleinen Fassung (Freigaben, Datei-Sicht, Netzerkennung): **Ja.**
5. Installation über die Aktivierung (Betriebssystem-Paket, vorher am Testverbund prüfen; Produktion systemd, kein Docker): **Ja.**
6. Recht bleibt `system.server_config`: **Ja.**
7. Externer Valkey des Betreibers von Anfang an unterstützt: **Ja.**
8. Reihenfolge A (externer/manueller Valkey), B (Installationsknopf über die Aktivierung), C entfällt in der bisherigen Form
   (Verbundbetrieb = zwei unabhängige Valkey, nur noch Anzeige und Prüfung je Server): **Ja.** Geändert am 19.12.2026: **10.10.0.202 bekommt ebenfalls einen Valkey**, damit alle Server gleich laufen. Einspielen und Aktivieren dort nur durch den Anwender, mit Sicherung.

Ergänzend festgelegt:
- Valkey läuft **ohne Speichern auf die Festplatte** (kein RDB, kein AOF) und gehört **nicht in die Datensicherung**.
  Nach Wiederherstellung einer Sicherung und nach jedem Update wird der Zwischenspeicher geleert, damit keine alten
  Freigaben oder Sichten zurückkehren.
- Bau erst nach dem Merge der Pakete 0.82.284 bis 0.82.287 (gleiche Dateien).
- **Alle Server gleich (Anwender 19.12.2026):** Einzelserver (10.10.0.202), beide Verbundserver und jede weitere Installation laufen mit Valkey nach demselben Muster (lokal, ohne Speichern, geleert nach Wiederherstellung und Update). Der Rückfall auf die Datenbank bleibt als Notbetrieb erhalten, wird aber nicht mehr als Normalfall für Einzelserver behandelt.
