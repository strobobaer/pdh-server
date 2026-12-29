# Kennwort-Tresor für jeden Benutzer (Vaultwarden) – Entwurf, 29.12.2026

**Status: Antworten des Anwenders eingearbeitet, Probe (Etappe 0) im Labor bestanden, alle Fragen beantwortet (Abschnitt 11).** Stand `main`
0.82.492, Vaultwarden 1.38.0. „Probe“ heißt: im Labor ausprobiert (Abschnitt 10); „zu prüfen“ heißt: nicht belegt.

**Entschieden (29.12.2026):** Vaultwarden als abschaltbarer Zusatzdienst auf dem eigenen Server, zuerst im Testverbund; persönliche Tresore und
gemeinsame Kennwörter. Ohne den Dienst läuft das PDH voll. (1) Erst Probe, dann Etappen 1–3. (2) **Auch über Cloudflare** erreichbar.
(3) **2–3 Hauptverwalter und je Abteilung eigene Verwalter.** (4) **Kontowiederherstellung für alle Pflicht.** (5) Gesperrte Konten bleiben
90 Tage, dann Erinnerung; gelöscht wird nur von Hand. (6) **Abteilungsverwalter so lassen wie empfohlen** (Personen bestätigen nur
Hauptverwalter). (7) **Eigenes SMTP-Postfach nur für den Tresor**; die Zugangsdaten trägt der Anwender selbst in der Oberfläche ein.
(8) Auf dem eigenen Server (`pipi`) erst nach bestandener Probe im Testverbund.

## 1. Kurzfassung

- **Empfehlung nach der Probe: bauen wie geplant**, mit den Änderungen aus Abschnitt 10 (Folgen).
- **Geht:** einladen, sperren, Sitzungen beenden, Gruppen pflegen, Zustand anzeigen, sichern, zurückspielen, ohne Docker betreiben.
- **Geht nicht automatisch:** Mitglieder **bestätigen** und **Sammlungen anlegen**. Beides braucht den Schlüssel der Organisation, den nur
  Hauptverwalter haben. Je neue Person bleibt ein Handgriff eines **Hauptverwalters**; Abteilungsverwalter können es nicht.
- **Voraussetzung:** ein eigener SMTP-Zugang. Ohne ihn wirkt die Pflicht-Wiederherstellung nicht.
- **Ehrliche Grenze:** Das PDH liest nie Kennwörter. Wer aber den **Server** beherrscht, kann eine veränderte Tresor-Webseite ausliefern und
  Kennwörter abgreifen [Q1]. Über Cloudflare gilt das auch für Cloudflare. Deshalb Apps und Browser-Erweiterung empfehlen.

## 2. Was die Quellen belegen (Stand 29.12.2026)

| Thema | Befund | Quelle |
|---|---|---|
| Version | **1.38.0** vom 20.12.2026. Für Apps ab 2026.12.0 Pflicht. 1.37.4, 1.37.5 und 1.38.0 enthalten Sicherheitskorrekturen: **Updates müssen zügig kommen** | [Q2] |
| Lizenz | AGPL-3.0. Unveränderter Betrieb ist frei (§ 2); den Quelltext anbieten muss, wer eine **geänderte** Fassung übers Netz bereitstellt (§ 13) | [Q3] |
| Marke | „Vaultwarden“ ist nicht mit Bitwarden verbunden. Bitwardens Regeln: Name nur zur Bezeichnung der Bitwarden-Produkte, kein Logo ohne Erlaubnis, nicht in Domain- oder Produktnamen | [Q4] [Q5] |
| Prüfungen | BSI (Version 1.30.3, 2024) und ERNW (Oktober 2024, drei Lücken) | [Q6] |
| Installation | **Keine fertigen Programme zum Herunterladen.** Offiziell: Programm und Webseite aus dem Alpine-Image entnehmen (statisch gebaut, geht ohne Docker). Selbst bauen: Rust. Debian-Pakete nur von Dritten (z. B. `dionysius/vaultwarden-deb`, 1.38.0-1 vom 21.12.) | [Q7] [Q8] |
| Datenbank | SQLite, MySQL/MariaDB oder PostgreSQL. Der Wechsel SQLite → PostgreSQL ist „unsupported“, also **gleich richtig anfangen** | [Q9] |
| Sicherung | Datenbank und `attachments/` Pflicht; `rsa_key*` und `config.json` empfohlen; `sends/`, `icon_cache/` verzichtbar. Eingebauter Sicherungsbefehl nur für SQLite | [Q10] |
| HTTPS | Die Webseite läuft nur mit HTTPS (Web Crypto) | [Q4] |
| Adresse | Eigene Unteradresse ist der Normalfall; Unterpfad geht, hat aber Eigenheiten (Schrägstrich am Ende) | [Q11] |
| Live-Abgleich | WebSocket am selben Port, ab Werk an. **Handys** brauchen den Push-Dienst von Bitwarden (Kennung von bitwarden.com, Google/Apple); sonst Abgleich von Hand oder beim Öffnen | [Q12] [Q13] |
| Passkeys | Anmelden mit Passkey seit 1.38.0 (Webseite, Erweiterung in Chrome/Edge/Opera). Mit PRF entsperrt er auch; das Master-Kennwort bleibt Rückfall | [Q2] [Q14] |
| Apps | Offizielle Apps und Erweiterungen, eigene Adresse unter „Self-hosted“. Zentral vorbelegbar: Gruppenrichtlinie (Erweiterung), MDM (Handy) | [Q15] [Q16] |

**AGPL für uns:** Vaultwarden läuft als eigener Prozess, das PDH spricht nur über HTTP mit ihm. Nach der FSF sind so verbundene Programme
normalerweise getrennt, die Grenze ist aber eine Rechtsfrage [Q17]. Regeln daraus: Programm **nie ändern**, nichts davon ins PDH übernehmen,
nicht mit dem PDH ausliefern, sondern beim Einrichten vom Hersteller holen; Lizenzhinweis und Link auf der Karte. Keine Rechtsberatung;
vor einem Verkauf des PDH prüfen lassen.

## 3. Was die Schnittstellen wirklich können

| Aufgabe | Weg | Ergebnis |
|---|---|---|
| Konto einladen | `POST /admin/invite`; oder Import (unten) | ja; mit SMTP per Link, ohne SMTP darf sich die Adresse registrieren |
| Sperren, entsperren | `POST /admin/users/<id>/disable`, `/enable` | ja; Sperren beendet auch alle Sitzungen und löscht die Geräte |
| Nur Sitzungen beenden | `/admin/users/<id>/deauth` | ja |
| Zweiten Faktor zurücksetzen, Konto löschen | `/remove-2fa`, `/delete` | ja; Löschen nimmt den persönlichen Tresor endgültig mit |
| Zustand lesen | `GET /admin/users` | Adresse, gesperrt, zuletzt aktiv, 2FA ja/nein, Stand der Mitgliedschaft |
| Mitglieder und Gruppen abgleichen | „Public API“: in Vaultwarden **nur ein Weg**, `POST /api/public/organization/import` | einladen, Zugang zur Organisation entziehen/zurückgeben, Gruppen anlegen und füllen |
| Mitglied **bestätigen** | nur im Tresor durch einen Verwalter | **nein**: Der Schlüssel der Organisation wird dabei für die Person verschlüsselt |
| Automatisch bestätigen | Bitwarden-Funktion, in Vaultwarden „not implemented yet“ | nein (und laut Bitwarden mit Risiko, [Q18]) |
| Sammlung anlegen, Gruppe zuweisen | nur im Tresor | **nein**, einmalig von Hand je Abteilung |

Belege: `src/api/admin.rs`, `src/api/core/public.rs`, `src/api/core/organizations.rs`, `src/db/models/org_policy.rs` [Q19]. Bitwardens
eigene Public API kann mehr [Q20]; das gilt hier **nicht**. `/admin` ist keine zugesagte Schnittstelle und kann sich je Version ändern:
Das PDH prüft nach jedem Update mit einem Probeabruf und schaltet den Abgleich sonst ab, statt zu raten.

**Eigenheiten des Imports:** Er ersetzt die Mitglieder einer Gruppe jedes Mal ganz (immer vollständig senden); `overwriteExisting` bleibt
immer **aus** (löscht sonst Mitglieder); „Owner“ fasst er nie an; er gibt Entzogenen den Zugang zurück, sobald sie wieder in der Liste
stehen – Gesperrte also **nie** als aktiv senden. **Gruppen sind Beta** („contains known issues“) und ab Werk aus [Q21]; in der Probe
fehlerfrei. Rückfall: Sammlungen je Person von Hand zuweisen; das PDH zeigt dann nur, was zu tun ist.

**Anmeldung über das PDH (OpenID Connect): nicht in dieser Fassung.** Das Master-Kennwort bliebe trotzdem nötig [Q22], das PDH müsste erst
Anbieter werden, und ohne PDH käme niemand neu an den Tresor – gerade dann braucht man Kennwörter. Bei Bedarf eigener Entwurf.

## 4. Betrieb auf dem Server

- **Programm:** Der Update-Agent holt das Alpine-Image, prüft jede Schicht gegen den Digest, entnimmt `vaultwarden` und `web-vault`, prüft den
  **Herkunftsnachweis** (muss aus `release.yml` des Herstellers zum Versions-Tag stammen [Q24]) und legt sie unter
  `/opt/pdh-tresor/<Version>/` ab. Kein Docker, kein Rust, keine Fremdpakete. `svc_registry.go` kennt Registries schon, das Entpacken ist neu.
- **Dienst:** `pdh-tresor.service`, eigener Benutzer ohne Anmeldung, gehärtet nach Vorlage des Herstellers [Q25], nur `127.0.0.1`, Port frei
  gewählt und geprüft. Einstellungen in `/etc/pdh-tresor/tresor.env` (nur root).
- **Datenbank:** eigene Datenbank `pdh_tresor` mit eigener Rolle in der vorhandenen PostgreSQL, weil der Verbund PostgreSQL als Ganzes
  spiegelt. Die PDH-Rolle bekommt **kein** Recht darauf.
- **Feste Einstellungen:** Registrierung nur mit Einladung, neue Organisationen nur durch Hauptverwalter, Kennworthinweise aus, Symbole aus
  dem Internet aus (verraten besuchte Seiten), Bremsen an, `IP_HEADER` = `X-Real-IP` (setzt immer nginx), Handy-Push aus.
- **E-Mail: Pflicht.** Eigener SMTP-Zugang; den PDH-Versand über Microsoft Graph kann Vaultwarden nicht mitbenutzen. Die Karte schaltet den
  Tresor erst nach einer erfolgreichen Testmail ein.
- **Adresse:** eine eigene Unteradresse, z. B. `tresor.<domain>`, innen und außen gleich, Zertifikat aus `certs.go` (Let's Encrypt über DNS).
  Kein Unterpfad (gleiche Herkunft im Browser: eine Lücke im PDH träfe den Tresor), kein Einbetten ins PDH.

### Zugang über Cloudflare

Der Zugang von außen ist ein **eigener Schalter**, ab Werk aus. Er lässt sich erst einschalten, wenn die Richtlinien aus Abschnitt 7 wirken,
alle Hauptverwalter einen zweiten Faktor haben und die Prüfung von `/admin` von außen „gesperrt“ ergibt.

- **Zwei getrennte Eingänge in nginx:** Heimnetz/Tailnet mit TLS; Tunnel nur auf `127.0.0.1` mit eigenem Port. Nur der Tunnel-Eingang
  übernimmt den Absender aus `CF-Connecting-IP`, der andere überschreibt ihn. So bremst Vaultwarden den Angreifer und nicht alle
  zusammen, und niemand kann eine Adresse vortäuschen. Cloudflare verlangt dafür eine gesicherte Strecke wie den Tunnel [Q30].
- **`/admin` antwortet an beiden Eingängen mit 404**, auch in Schreibweisen wie `//admin` und `%61dmin`. Ebenso `/api/public` (Import). Das PDH
  spricht beides nur direkt über `127.0.0.1` an. Der Agent prüft die Sperre nach jeder Änderung und täglich; ist sie offen: Zugang zu, Alarm.
- **Cloudflare-Regeln:** Sperrregel für `/admin` und `/api/public` als zweite Schranke; auf Wunsch Sperre fremder Länder; Begrenzung für
  `/identity/`. Der kostenlose Tarif hat 5 eigene Regeln und **eine** Begrenzung mit 10 s Zähl- und Sperrzeit [Q31] [Q32], das ist nur Zugabe.
  Keine Bot-Abfragen und kein Cloudflare Access davor: Apps können sie vermutlich nicht beantworten (zu prüfen).
- **Verteiltes Durchprobieren** (viele Adressen) hält die Bremse nicht auf. Dagegen helfen nur zweiter Faktor, langes Master-Kennwort
  und der Alarm bei Häufung (aus dem Dienstprotokoll).
- **Cloudflare sieht mit:** Dort endet die Verschlüsselung der Strecke. Tresorinhalte bleiben verschlüsselt, Adressen und Zeiten sind sichtbar.
- **Sicherheitsversionen:** Der Agent sieht alle 6 Stunden nach neuen Versionen. Meldung sofort an `vault.admin`, nach 3 Tagen täglich, nach
  7 Tagen Vorschlag, den Zugang von außen zu schließen (Knopf, nie von selbst). Eine neue Version braucht **kein** PDH-Update: Zugelassen
  ist, was den Herkunftsnachweis besteht und im selben Hauptstand (1.x) liegt. Installiert wird per Knopf, mit Sicherung und Rückfall.

## 5. Einfügen in vorhandene Muster

| Muster | Heute | Für den Tresor |
|---|---|---|
| Aktivierung | Valkey: `cache_valkey.go`, Auftrag an den Agenten, Verlauf auf der Karte | gleich: Einrichten, Prüfen, Einschalten, Abschalten, Entfernen (Daten bleiben, getrennt löschen) |
| Updates | `service_update.go`, `svc_*.go`: Container; Ablauf sichern, tauschen, prüfen, zurück | gleicher Ablauf, neue Art „systemd-Programm“. Vorher `pg_dump` wie bei n8n; Rückfall nur mit Datenbank zusammen |
| Protokolle | `cmd/update-agent/logs.go`, `server_log_sources.go` | neue Quelle „Kennwort-Tresor“ (journald), `access_token` in Adressen ausblenden |
| Dienste-Menü | `services.go` | Eintrag öffnet neues Fenster |
| Zertifikate | `certs.go` | neue Rolle, siehe 4 |
| Wiederaufbau | `dr_apps.go`, `pdh-restore.sh` | neue Quelle `/var/lib/pdh-tresor` und Einstellungen; Datenbank steckt in der Grundsicherung |
| Ausfallschutz | `nextcloud.go` in `cmd/pdh-ha` | siehe 6 |

**Sicherung:** Grundsicherung samt Protokollen (Wiederaufbau) enthält die Tresor-Datenbank von selbst; die Sicherung in der Oberfläche nur die
Tabellen des PDH (`backup.go`). Ein Zurückspielen des ganzen Servers setzt auch den Tresor zurück: Neuere Kennwörter fehlen dann.
Deshalb zusätzlich täglich ein eigener `pg_dump`, einzeln zurückspielbar. Nach dem Zurückspielen zeigen Geräte ihren alten Stand, bis man
dort den Abgleich erzwingt (Probe); das PDH beendet deshalb danach alle Sitzungen und nennt den Schritt. Sicherungen enthalten nur verschlüsselte Tresore, aber Adressen im
Klartext, und ein schwaches Master-Kennwort lässt sich daraus in Ruhe erraten: Sicherungsziel schützen, langes Master-Kennwort verlangen.

## 6. Verbund und Rollentausch

Heute steuert `pdh-ha` nur PDH, Cloudflare-Tunnel und Nextcloud; für Grafana und n8n gibt es dort nichts.

- **Nur am aktiven Server**, neuer Schalter nach dem Muster `newNextcloudCtl`: Start erst, wenn PostgreSQL dort beschreibbar ist (sonst bricht das Programm
  sofort ab, Probe); Stopp mit Frist. Kein eigener Autostart. Fehler am Tresor sind nur Alarme und lösen **nie** einen Rollentausch aus.
- **Daten:** Datenbank über die vorhandene Replikation. Sie ist im Normalfall synchron, schaltet bei fehlendem Partner aber auf asynchron
  (`internal/ha/sync.go`). „Kein Datenverlust“ gilt also genau wie beim PDH selbst, nicht darüber hinaus.
- **Dateien:** `/var/lib/pdh-tresor` (Anhänge, `rsa_key*`) als neue Spiegelquelle mit Sofort-Übertragung, ohne Symbol-Zwischenspeicher. Der
  Benutzer braucht an beiden Servern dieselbe Nummer (`mirror_uids.go`). Ohne `rsa_key*` müssten sich alle neu anmelden. Fehlt nach einer
  harten Übernahme ein Anhang, wird er gemeldet. Empfehlung: Anhänge zunächst abschalten oder klein begrenzen.
- **nginx-Seite:** `/etc/nginx` wird nur mit „Nextcloud mitnehmen“ gespiegelt. Die Tresor-Seite legt deshalb jeder Agent selbst an.
- **Update:** erst das Programm am passiven Server ablegen, dann am aktiven tauschen. Beim Tausch startet nie eine ältere Version auf einer
  schon umgestellten Datenbank: Vaultwarden verhindert das **nicht selbst** (Probe), also eigener Versionsmerker, sonst Start verweigern.
- **Während des Tausches:** entsperrte Apps zeigen Kennwörter weiter, nur lesend [Q26].

## 7. Rollen, Richtlinien und Abgleich PDH → Tresor

**Eine Organisation „Betrieb“** (Name frei), je Abteilung eine Gruppe (Kennung = Abteilungs-ID) und eine Sammlung. Nichts wird vererbt.

| Rolle | Im Tresor | Darf | Darf nicht |
|---|---|---|---|
| Hauptverwalter (2–3) | mindestens zwei „Owner“, sonst „Admin“ | bestätigen, Sammlungen anlegen, Richtlinien, Konten wiederherstellen; sehen **alle** gemeinsamen Kennwörter | persönliche Tresore lesen – außer nach Wiederherstellung |
| Abteilungsverwalter | „User“ mit „Kann verwalten“ an der **eigenen** Sammlung | Kennwörter pflegen, Personen in die eigene Sammlung aufnehmen und entfernen | andere Sammlungen sehen, einladen, **bestätigen**, sperren, wiederherstellen |
| Mitglied | „User“ über die Gruppe | Kennwörter der Abteilung nutzen | verwalten |

Die Rolle „Custom“ (früher „Manager“) nehmen wir nicht: experimentell, und „Mitglieder verwalten“ gälte für den ganzen Betrieb.

**Richtlinien, einzuschalten vor der ersten Einladung** (Reihenfolge ist wichtig, die Karte prüft sie):
1. „Einzelne Organisation“ (verlangt die nächste). 2. Kontowiederherstellung mit **automatischer Aufnahme**. 3. Zwei-Faktor-Pflicht.
4. Master-Kennwort mindestens 14 Zeichen.

- **Wiederherstellung:** Die Aufnahme geschieht beim Annehmen der Einladung. Wer **vorher** Mitglied war, wird nie von selbst aufgenommen und
  muss es selbst tun. Das PDH bestätigt den Stand je Person und meldet Fehlende. Zurücksetzen können nur Hauptverwalter. Danach kennen sie
  das neue Kennwort, und Vaultwarden **erzwingt keinen Wechsel**: Die Person muss es sofort selbst ändern (Aufgabe im PDH).
- **Hauptverwalter sind von beiden Pflichten ausgenommen.** Ihren zweiten Faktor überwacht deshalb das PDH; für ihr eigenes Kennwort gibt es
  den Notfallzugang untereinander [Q28] (nicht geprobt) und einen Umschlag im Tresorschrank. Ein „Admin“ kann laut Quelltext keinen „Owner“ zurücksetzen.
- **Aufklärung vor der Einladung (Pflicht):** Vaultwarden selbst zeigte beim Beitritt keinen Hinweis. Deshalb lädt das PDH erst ein, wenn die
  Person diesen Text gelesen und bestätigt hat (Zeitpunkt und Textfassung gespeichert): *„Die Hauptverwalter können dein Konto
  zurücksetzen und damit auch deinen persönlichen Tresor öffnen. Du bekommst dann eine E-Mail. Lege private Kennwörter besser woanders ab.“*
- **Datenschutz/Betriebsrat:** Wiederherstellung, Aufklärungstext, Tresor-Ereignisse („zuletzt aktiv“) und Cloudflare gehören in die ohnehin
  offene Klärung. **Vor den ersten echten Personen**; der Bau hängt nicht daran.

**Abgleich**

- **Wer:** aktive Personen mit Recht `vault.use`, bestätigter Aufklärung und E-Mail-Adresse. Keine Systembenutzer, Terminals, Gäste. Fehlende
  oder doppelte Adresse: melden statt raten. Äußere Kennung ist die PDH-ID; ändert sich die Adresse, hält der Abgleich an.
- **Neue Personen:** „Tresor einrichten“ → Aufklärung → Einladung → Konto anlegen, zweiter Faktor → **Hauptverwalter vergleicht den
  Fingerabdruck und bestätigt im Tresor**. Das PDH erinnert („3 Personen warten auf Bestätigung“).
- **Zweiter Faktor fehlt:** Mitglieder verlieren sofort den Zugang zur Organisation. Nach dem Einrichten gibt der nächste Lauf ihn zurück.
- **Abteilungswechsel:** Gruppe wechselt mit dem nächsten Lauf (sofort angestoßen, sonst alle 15 Minuten) und wirkt gleich. Was ein
  Abteilungsverwalter **von Hand** zugewiesen hat, nimmt der Abgleich nicht weg: Das PDH erinnert ihn daran.
- **Ausscheiden:** Wird das PDH-Konto deaktiviert – über **jeden** Weg, auch domainctl und Verzeichnisabgleich – folgt sofort: Konto sperren
  (beendet Sitzungen) und Zugang entziehen. Der Auftrag steht in der Datenbank und wird wiederholt, bis er bestätigt ist; nach 15 Minuten
  ohne Erfolg Alarm. Die Deaktivierung im PDH wartet nie darauf. Dazu eine Aufgabe „Gemeinsame Kennwörter der Abteilung … ändern“, denn
  ein Gerät ohne Netz behält seine Kopie.
- **Nach 90 Tagen** Erinnerung an `vault.admin` („Konto löschen oder behalten“), danach alle 30 Tage. Gelöscht wird **nie** von selbst.
- **Zurückgekehrt:** Entsperren nur durch den Bereichsadministrator; danach stellt der Abgleich die Mitgliedschaft wieder her.

## 8. Rechte, Bedrohungen, Vergessenes

Rechte (Migration, `hierarchy.go`, `twofa.go`, Rollen, Kategorie „Dienste“): `vault.use` (eigener Zugang; ab Werk niemand, da neue Funktion),
`vault.view` (Zustand und Abgleich), `vault.manage` (einladen, sperren, wiederholen; mit Abteilungsebene) → `vault.view`, `vault.admin`
(Bereichsadministrator; 2FA zurücksetzen, Konto löschen, entsperren). Einrichten, Abschalten und Update zusätzlich `system.server_config`
bzw. `system.service_update_run`. Haupt- und Abteilungsverwalter sind Rollen **im Tresor** (Abschnitt 7); das PDH zeigt sie an, vergibt sie aber nicht.

| Bedrohung | Absicherung |
|---|---|
| Admin-Schlüssel gestohlen (kann alle löschen, 2FA entfernen, Rollen ändern, nicht lesen) | zufällig je Server-Verbund, in Vaultwarden als Argon2-Prüfwert, im PDH versiegelt (`secret_seal.go`); `/admin` nur auf `127.0.0.1`, an jedem Eingang gesperrt |
| PDH übernommen | Angreifer kann sperren und löschen: Löschen verlangt Kennwort und 2FA, tägliche Sicherung. Gefälschte Mitglieder fallen beim Fingerabdruck auf |
| Server übernommen | nicht abwehrbar (Abschnitt 1); Apps statt Webseite, zeitnahe Updates |
| Durchprobieren | eingebaute Bremsen (Anmeldung 60 s/10, Admin 300 s/3 [Q21]), 2FA-Pflicht per Tresor-Richtlinie, Alarm bei Häufung |
| Offenes Internet | Abschnitt 4 „Zugang über Cloudflare“; mit einem Knopf zu schließen, Heimnetz und Tailnet laufen weiter |
| Hauptverwalter missbraucht Wiederherstellung | Person bekommt eine E-Mail, ihr altes Kennwort geht nicht mehr; Ereignis im PDH-Protokoll (zu bauen) |
| Geheimnisse im Protokoll | nur Vorgang, Person, Ergebnis; nie Schlüssel, Einladungslinks, Antworttexte; `SSO_DEBUG_TOKENS` nie an |

**Master-Kennwort vergessen:** Niemand kann es zurückholen, auch das PDH nicht [Q27]. Ein Hauptverwalter setzt das Konto über die
Wiederherstellung zurück [Q29]; der Inhalt bleibt erhalten. Verlässt jemand die Organisation (das bleibt möglich), endet auch dieser Schutz.

## 9. Oberfläche (nur neuer Rahmen)

- **Seite „Kennwörter“** im Bereich Dienste, für alle mit `vault.use`: eigener Stand in fünf Schritten (aufgeklärt, eingeladen, Konto
  angelegt, bestätigt, App verbunden), „Tresor öffnen“, Adresse zum Kopieren und als QR-Code, Links zu den offiziellen Apps, Vorsorge-Hinweis.
- **Seite „Tresor verwalten“** (`vault.view`): Liste mit Stand, Abteilung, 2FA, zuletzt aktiv; offene Bestätigungen, Fehler, Abgleich jetzt.
  Aktionen im Menüband, ausgegraut ohne Recht. **Karte** in den Server-Einstellungen: Einrichten, Version, Zertifikat, Sicherung, Verbund.
- **Widget „Kennwort-Tresor“:** eigener Stand; mit `vault.view` zusätzlich offene Bestätigungen und Störungen, Abteilungsgrenze wie die Seite.
- **Handbuch:** Kapitel „Kennwörter“ (einrichten, App verbinden, teilen, vergessen, ausscheiden) und Abschnitt in „Administration“.
- **Bezeichnung:** „Kennwörter“ bzw. „Kennwort-Tresor“, dazu „betrieben mit Vaultwarden, nicht verbunden mit Bitwarden“; keine Logos.
- Ist der Dienst aus, verschwinden Seite, Menüpunkt und Widget; kein anderer Teil des PDH fragt ihn ab.

## 10. Probe (Etappe 0), 29.12.2026

Auf dem Entwicklungsrechner in eigenen Containern, mit erfundenen Personen, eigenem Zertifikat und Fangpostfach; bedient mit der offiziellen
Kommandozeile (2026.11.2) und der Weboberfläche in Edge. Danach alles entfernt.

| Prüfpunkt | Ergebnis |
|---|---|
| Einladen über `/admin`; ohne Einladung registrieren | geht; ohne Einladung abgelehnt |
| Import: einladen, Gruppen (Beta) füllen und entziehen | geht, wirkt beim nächsten Abgleich des Geräts |
| Sperren, entsperren, Sitzungen beenden | geht; Entsperren allein gibt die Mitgliedschaft nicht zurück, erst der Import |
| Bestätigen | nur Hauptverwalter, von Hand |
| Abteilungsverwalter | sieht nur die eigene Sammlung; 11 fremde Aktionen über die Schnittstelle alle abgelehnt. **Aber:** er sieht die Adressen aller Mitglieder und kann Personen anderer Abteilungen in seine Sammlung aufnehmen. Die Bedienung dafür in der Oberfläche wurde nicht angesehen |
| Pflicht-Wiederherstellung | wirkt für neue Mitglieder, **nicht** für vorhandene; Rückzug abgelehnt; Zurücksetzen durch Hauptverwalter geht, persönlicher Eintrag danach lesbar; Abteilungsverwalter abgelehnt; ohne SMTP fehlt der Menüpunkt und die Richtlinie ist laut Quelltext **wirkungslos** |
| Zwei-Faktor-Richtlinie | wirkt sofort für Mitglieder; **Hauptverwalter ausgenommen** |
| `/admin` von außen, Bremse hinter dem Tunnel-Eingang | überall 404; nach 10 Fehlversuchen gesperrt, nur dieser Absender; gefälschte Absender wirken nicht (Cloudflare nachgestellt) |
| PostgreSQL 18, sichern, zurückspielen | geht im laufenden Betrieb; Einträge lesbar, der spätere fehlt wie erwartet. Geräte zeigen ihn bis zum erzwungenen Abgleich |
| Programm entnehmen, ohne Docker auf Ubuntu 24.04 | geht: 10 s, 240 MB, rund 39 MB Arbeitsspeicher, lauscht ab Werk nur auf `127.0.0.1` |
| Herkunftsnachweis | ohne GitHub-Anmeldung abrufbar und gültig, geprüft mit `gh`; die Prüfung im Agenten ohne `gh` ist zu bauen |
| Harter Abbruch (Programm und Datenbank) | läuft nach wenigen Sekunden wieder, gespeicherter Eintrag vorhanden |
| Ältere Version (1.37.5) auf Datenbank von 1.38.0; Datenbank nur lesend | ältere startet **ohne Warnung**; nur lesend bricht der Start ab |

**Nicht geprüft:** echtes Cloudflare, Handy-Apps und Erweiterung, systemd-Einheit, Rollentausch, Anhänge, Update auf eine neuere Version,
Sperre von `/api/public`, Verhalten mit vielen Personen.

**Folgen:** SMTP wird Voraussetzung (Etappe 1). Richtlinien und Aufklärung kommen **vor** die erste Einladung, der Zugang von außen kommt
**nach** beidem (Etappe 3). Versionsmerker ist Pflicht (Etappe 2). Das PDH überwacht Wiederherstellung und zweiten Faktor je Person.

### Etappen und Aufwand (verglichen mit früheren Paketen)

| Etappe | Inhalt | Aufwand |
|---|---|---|
| 1 Dienst | Agent (Einrichten, Nachweis, Update, Rückfall), nginx und Zertifikat, SMTP, Sicherung, Protokolle, Karte, Rechte, Versionsmeldung | groß (wie Valkey plus Teile der Dienst-Updates) |
| 2 Verbund | Schalter in `pdh-ha`, Spiegelquelle, Versionsmerker, Wiederaufbau; Probe mit Rollentausch | mittel bis groß, heikelster Teil |
| 3 Personen und Zugang von außen | Aufklärung, Einladen, Richtlinien prüfen, Sperren, 90 Tage, Gruppen, Widget, Handbuch; danach Tunnel-Eingang und Cloudflare; Probe mit Handy-App und Erweiterung | groß |
| 4 später | Anmeldung über das PDH, Handy-Push, Auswertung der Tresor-Ereignisse | je eigener Entwurf |

**Warum nicht nur verlinken?** Speichern, Teilen und Apps gäbe es auch so. Der Gewinn liegt im sicheren Ausscheiden, in Sicherung, Updates und
Verbund. Der Preis ist dauerhafte Pflege, weil `/admin` keine zugesagte Schnittstelle ist. Mit Zugang aus dem Internet zählt das mehr als vorher.
Auf `pipi` erst nach bestandenem Rollentausch und geprobter Rücksicherung im Testverbund. Echte Kennwörter erst danach eintragen.

## 11. Fragen und Antworten (alle beantwortet, 29.12.2026)

| Frage | Antwort des Anwenders |
|---|---|
| Abteilungsverwalter können neue Personen nicht bestätigen und ihre Kennwörter auch Personen anderer Abteilungen zeigen | so lassen wie empfohlen; keine eigene Organisation je Abteilung |
| Wie viele Verwalter? | 2–3 Hauptverwalter und je Abteilung eigene |
| Kontowiederherstellung | für alle Pflicht |
| Zugang von außen | auch über Cloudflare (Etappe 3) |
| Gesperrte Konten | 90 Tage behalten, dann Erinnerung |
| SMTP-Zugang | eigenes Postfach nur für den Tresor; der Anwender trägt die Zugangsdaten selbst in der Oberfläche ein |
| Eigener Server | erst nach bestandener Probe im Testverbund |

Hinweis zur Kontowiederherstellung: „Für alle Pflicht“ gilt technisch nicht für die 2–3 Hauptverwalter selbst (Abschnitt 7).

## 12. Quellen (abgerufen 29.12.2026)

V = `https://github.com/dani-garcia/vaultwarden`, W = `V/wiki`, B = `https://bitwarden.com/help`.
[Q1] V/blob/main/THREAT_MODEL.md · [Q2] V/releases (1.38.0, 1.37.5, 1.37.4) · [Q3] V/blob/main/LICENSE.txt · [Q4] V#readme ·
[Q5] https://github.com/bitwarden/server/blob/main/TRADEMARK_GUIDELINES.md · [Q6] W/Audits · [Q7] W/Pre-built-binaries, W/Building-binary ·
[Q8] W/Third-party-packages, https://github.com/dionysius/vaultwarden-deb/releases · [Q9] W/Using-the-PostgreSQL-Backend ·
[Q10] W/Backing-up-your-vault · [Q11] W/Using-an-alternate-base-dir, W/Hardening-Guide · [Q12] W/Enabling-WebSocket-notifications ·
[Q13] W/Enabling-Mobile-Client-push-notification · [Q14] B/login-with-passkeys/ · [Q15] B/change-client-environment/ ·
[Q16] B/configure-clients-selfhost/ · [Q17] https://www.gnu.org/licenses/gpl-faq.html · [Q18] B/automatic-confirmation/ ·
[Q19] V/tree/main/src (Commit 967a1c78) · [Q20] B/public-api/ · [Q21] V/blob/main/.env.template ·
[Q22] W/Enabling-SSO-support-using-OpenId-Connect · [Q24] V/blob/main/.github/workflows/release.yml ·
[Q25] W/Setup-as-a-systemd-service · [Q26] B/using-bitwarden-offline/ · [Q27] B/forgot-master-password/ · [Q28] B/emergency-access/ ·
[Q29] B/account-recovery/ · [Q30] https://developers.cloudflare.com/fundamentals/reference/http-headers/ ·
[Q31] https://developers.cloudflare.com/waf/custom-rules/ · [Q32] https://developers.cloudflare.com/waf/rate-limiting-rules/. Bitwardens Hilfe beschreibt Bitwardens eigenen Server; für Vaultwarden gilt im Zweifel der Quelltext.
