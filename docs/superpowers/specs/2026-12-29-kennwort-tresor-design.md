# Kennwort-Tresor für jeden Benutzer (Vaultwarden) – Kurzentwurf, 29.12.2026

**Status: Entwurf, wartet auf Antworten (Abschnitt 11).** Stand `main` 0.82.492. Am Code des PDH und am Quelltext von Vaultwarden
(1.38.0 bzw. `main` vom 27.12.2026) gelesen; **nichts installiert oder ausprobiert**. „Zu prüfen“ heißt: nicht belegt.

**Entschieden (29.12.2026):** Vaultwarden als abschaltbarer Zusatzdienst auf dem eigenen Server, zuerst im Testverbund; persönliche
Tresore und gemeinsame Kennwörter je Abteilung. Ein Master-Kennwort je Person bleibt nötig. Ohne den Dienst läuft das PDH voll.

## 1. Kurzfassung

- **Geht gut:** einladen, sperren, Sitzungen beenden, Abteilungen als Gruppen pflegen, Zustand anzeigen, sichern, umziehen.
- **Geht nicht automatisch:** Jemanden **bestätigen** und **Sammlungen anlegen**. Beides braucht den Schlüssel der Organisation, den nur
  Menschen im Tresor haben. Je neue Person bleibt also ein Handgriff eines Tresor-Verwalters.
- **Ehrliche Grenze:** Das PDH liest nie Kennwörter. Wer aber den **Server** beherrscht (root), kann eine veränderte Tresor-Webseite
  ausliefern und so Kennwörter abgreifen; das schreibt Vaultwarden selbst [Q1]. Deshalb Apps und Browser-Erweiterung empfehlen.
- **Empfehlung:** bauen, aber schlank (Etappen 1–3). Anmeldung über das PDH (OpenID Connect) vorerst nicht.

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
stehen. **Gruppen sind in Vaultwarden Beta** („contains known issues“) und ab Werk aus [Q21]. Das ist das größte technische Risiko und wird
in Etappe 0 geprüft. Rückfall: Sammlungen je Person von Hand zuweisen; das PDH zeigt dann nur, was zu tun ist.

**Anmeldung über das PDH (OpenID Connect):** Vaultwarden kann es, das Master-Kennwort bleibt trotzdem nötig [Q22]. Das PDH müsste
**Anbieter** werden. `mcp_oauth.go` gibt nur eigene Schlüssel an feste Ziele aus; es fehlen Anbieter-Beschreibung, signierter Ausweis
(`id_token`) mit Schlüsselliste, `userinfo` und Client-Kennwort. Der Entwurf vom 09.12. (`sso-oidc`) behandelt das PDH nur als **Kunden**.
Nutzen: eine Anmeldung mehr zentral. Nachteil: zweite Anmeldung vor dem Master-Kennwort, ohne PDH keine neue Anmeldung am Tresor – gerade
dann braucht man Kennwörter. „Vertraute Geräte“ statt Master-Kennwort (neu in 1.38.0) verlangen SSO und Kontowiederherstellung [Q23].
**Empfehlung: nicht in dieser Fassung**; eigener Entwurf, falls das PDH auch für andere Dienste Anbieter werden soll.

## 4. Betrieb auf dem Server

- **Programm:** Der Update-Agent holt das Alpine-Image der **festgelegten Version über den Digest**, entnimmt `vaultwarden` und `web-vault`,
  prüft Prüfsumme und Herkunftsnachweis (Hersteller signiert Images und Programme bei GitHub [Q24]; Prüfung ohne `gh` zu prüfen) und legt sie
  unter `/opt/pdh-tresor/<Version>/` ab. Der Zugriff auf Registries ist in `svc_registry.go` angelegt, das Entpacken ist neu. Kein Docker,
  kein Rust, keine Fremdpakete.
- **Dienst:** `pdh-tresor.service`, eigener Benutzer ohne Anmeldung, gehärtet nach der Vorlage des Herstellers [Q25], nur `127.0.0.1`,
  Port frei gewählt und geprüft. Einstellungen in `/etc/pdh-tresor/tresor.env` (nur root).
- **Datenbank:** eigene Datenbank `pdh_tresor` mit eigener Rolle in der vorhandenen PostgreSQL. Grund: Der Verbund spiegelt PostgreSQL als
  Ganzes, SQLite müsste als offene Datei kopiert werden und könnte beim Tausch Einträge verlieren. Die PDH-Rolle bekommt **kein** Recht darauf.
- **Feste Einstellungen:** Registrierung nur mit Einladung, neue Organisationen nur durch Tresor-Verwalter, Kennworthinweise aus,
  Symbole aus dem Internet aus (verraten sonst besuchte Seiten), Bremsen an, `IP_HEADER` passend zu nginx, Handy-Push aus.
- **E-Mail:** eigener SMTP-Zugang empfohlen. Ohne SMTP ist nicht nachgewiesen, dass die eingeladene Adresse der Person gehört; dann schützt
  nur der Vergleich des Fingerabdrucks beim Bestätigen. PDH-Versand über Microsoft Graph kann Vaultwarden nicht mitbenutzen.
- **Adresse:** eigene Unteradresse, z. B. `tresor.<domain>`, mit Zertifikat aus `certs.go` (Let's Encrypt über DNS, kein offener Port nötig).
  Neu: eine nginx-Seite der Rolle „tresor“ im Agenten (`certSiteConf` ist das Muster, WebSocket ist dort schon enthalten). Kein Unterpfad:
  Tresor und PDH hätten sonst dieselbe Herkunft im Browser, eine Lücke im PDH träfe den Tresor. Kein Einbetten ins PDH (ab Werk
  gesperrt, und so soll es bleiben).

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
Deshalb zusätzlich täglich ein eigener `pg_dump`, einzeln zurückspielbar. Sicherungen enthalten nur verschlüsselte Tresore, aber Adressen im
Klartext, und ein schwaches Master-Kennwort lässt sich daraus in Ruhe erraten: Sicherungsziel schützen, langes Master-Kennwort verlangen.

## 6. Verbund und Rollentausch

Heute steuert `pdh-ha` nur PDH, Cloudflare-Tunnel und Nextcloud; für Grafana und n8n gibt es dort nichts.

- **Nur am aktiven Server**, neuer Schalter nach dem Muster `newNextcloudCtl`: Start erst, wenn PostgreSQL dort beschreibbar ist; Stopp mit
  Frist. Kein eigener Autostart. Fehler am Tresor sind nur Alarme und lösen **nie** einen Rollentausch aus.
- **Daten:** Datenbank über die vorhandene Replikation. Sie ist im Normalfall synchron, schaltet bei fehlendem Partner aber auf asynchron
  (`internal/ha/sync.go`). „Kein Datenverlust“ gilt also genau wie beim PDH selbst, nicht darüber hinaus.
- **Dateien:** `/var/lib/pdh-tresor` (Anhänge, `rsa_key*`) als neue Spiegelquelle mit Sofort-Übertragung, ohne Symbol-Zwischenspeicher. Der
  Benutzer braucht an beiden Servern dieselbe Nummer (`mirror_uids.go`). Ohne `rsa_key*` müssten sich alle neu anmelden. Fehlt nach einer
  harten Übernahme ein Anhang, wird er gemeldet. Empfehlung: Anhänge zunächst abschalten oder klein begrenzen.
- **nginx-Seite:** `/etc/nginx` wird nur mit „Nextcloud mitnehmen“ gespiegelt. Die Tresor-Seite legt deshalb jeder Agent selbst an.
- **Update:** erst das Programm am passiven Server ablegen, dann am aktiven tauschen. Beim Tausch startet nie eine ältere Version auf einer
  schon umgestellten Datenbank (Versionsmerker, sonst Start verweigern und melden).
- **Während des Tausches:** entsperrte Apps zeigen Kennwörter weiter, nur lesend [Q26].

## 7. Abgleich PDH → Tresor

- **Eine Organisation „Betrieb“** (Name frei), je Abteilung eine Gruppe (Kennung = Abteilungs-ID) und eine Sammlung. Unterabteilungen
  sind eigene Gruppen; nichts wird nach oben oder unten vererbt.
- **Wer:** aktive Personen mit Recht `vault.use` und E-Mail-Adresse. Keine Systembenutzer, Terminals, Gäste. Fehlende oder doppelte
  Adresse: melden statt raten. Die PDH-ID ist die äußere Kennung; ändert sich die Adresse, hält der Abgleich an und nennt den Fall.
- **Ablauf für neue Personen:** Knopf „Tresor einrichten“ → Einladung → Konto mit Master-Kennwort anlegen → **Verwalter vergleicht den
  Fingerabdruck und bestätigt im Tresor** → gemeinsame Kennwörter sichtbar. Das PDH erinnert („3 Personen warten auf Bestätigung“).
- **Abteilungswechsel:** Gruppe wechselt mit dem nächsten Lauf (sofort angestoßen, sonst alle 15 Minuten).
- **Ausscheiden:** Wird das PDH-Konto deaktiviert – über **jeden** Weg, auch domainctl und Verzeichnisabgleich – folgt sofort: Konto sperren
  (beendet Sitzungen) und Zugang zur Organisation entziehen. Der Auftrag steht in der Datenbank und wird wiederholt, bis er bestätigt ist;
  nach 15 Minuten ohne Erfolg Alarm. Die Deaktivierung im PDH wartet nie darauf. Gelöscht wird nie automatisch.
- **Sperren macht Gesehenes nicht ungesehen:** Ein Gerät ohne Netz behält seine Kopie, und Kennwörter kann man sich merken. Das PDH legt
  deshalb eine Aufgabe an: „Gemeinsame Kennwörter der Abteilung … ändern“.
- **Zurückgekehrt:** Entsperren nur durch den Bereichsadministrator, nicht von selbst.

## 8. Rechte, Bedrohungen, Vergessenes

Rechte (Migration, `hierarchy.go`, `twofa.go`, Rollen, Kategorie „Dienste“): `vault.use` (eigener Zugang; ab Werk niemand, da neue Funktion),
`vault.view` (Zustand und Abgleich), `vault.manage` (einladen, sperren, wiederholen; mit Abteilungsebene) → `vault.view`, `vault.admin`
(Bereichsadministrator; 2FA zurücksetzen, Konto löschen, entsperren). Einrichten, Abschalten und Update zusätzlich `system.server_config`
bzw. `system.service_update_run`. **Tresor-Verwalter** (Owner/Admin im Tresor) sind eine eigene Rolle dort; mindestens **zwei** Personen.

| Bedrohung | Absicherung |
|---|---|
| Admin-Schlüssel gestohlen (kann alle löschen, 2FA entfernen, Rollen ändern, nicht lesen) | zufällig je Server-Verbund, in Vaultwarden als Argon2-Prüfwert, im PDH versiegelt (`secret_seal.go`); nginx liefert `/admin` nach außen nie aus, nur `127.0.0.1` |
| PDH übernommen | Angreifer kann sperren und löschen: Löschen verlangt Kennwort und 2FA, tägliche Sicherung. Gefälschte Mitglieder fallen beim Fingerabdruck auf |
| Server übernommen | nicht abwehrbar (Abschnitt 1); Apps statt Webseite, zeitnahe Updates |
| Durchprobieren | eingebaute Bremsen (Anmeldung 60 s/10, Admin 300 s/3 [Q21]), 2FA-Pflicht per Tresor-Richtlinie, Alarm bei Häufung |
| Offenes Internet | nur Heimnetz und Tailnet (Frage 2). Cloudflare Access vor dem Tresor stört Apps vermutlich (zu prüfen) |
| Geheimnisse im Protokoll | nur Vorgang, Person, Ergebnis; nie Schlüssel, Einladungslinks, Antworttexte; `SSO_DEBUG_TOKENS` nie an |

**Master-Kennwort vergessen:** Niemand kann es zurückholen, auch das PDH nicht [Q27]. Drei Vorsorgewege: (1) **Notfallzugang** – eine
Vertrauensperson bekommt nach einer Wartezeit Lese- oder vollen Zugriff [Q28]; (2) **Kontowiederherstellung** durch Tresor-Verwalter, nur
nach vorherigem Beitritt [Q29]. Vaultwarden rechnet dann auch den **persönlichen** Tresor zu dem, was Verwalter erreichen [Q1], das muss
die Person wissen; (3) Ausdruck im Umschlag. Ohne Vorsorge bleibt nur ein neues, leeres Konto; gemeinsame Kennwörter sind nicht verloren,
solange ein weiterer Verwalter Zugriff hat.

**Mitlesen:** Tresor-Verwalter sehen **alle** gemeinsamen Kennwörter der Organisation (Frage 3), persönliche nicht (außer nach (2)).

## 9. Oberfläche (nur neuer Rahmen)

- **Seite „Kennwörter“** im Bereich Dienste, für alle mit `vault.use`: eigener Stand in vier Schritten (eingeladen, Konto angelegt,
  bestätigt, App verbunden), „Tresor öffnen“, Adresse zum Kopieren und als QR-Code, Links zu den offiziellen Apps, Vorsorge-Hinweis.
- **Seite „Tresor verwalten“** (`vault.view`): Liste mit Stand, Abteilung, 2FA, zuletzt aktiv; offene Bestätigungen, Fehler, Abgleich jetzt.
  Aktionen im Menüband, ausgegraut ohne Recht. **Karte** in den Server-Einstellungen: Einrichten, Version, Zertifikat, Sicherung, Verbund.
- **Widget „Kennwort-Tresor“:** eigener Stand; mit `vault.view` zusätzlich offene Bestätigungen und Störungen, Abteilungsgrenze wie die Seite.
- **Handbuch:** Kapitel „Kennwörter“ (einrichten, App verbinden, teilen, vergessen, ausscheiden) und Abschnitt in „Administration“.
- **Bezeichnung:** „Kennwörter“ bzw. „Kennwort-Tresor“, dazu „betrieben mit Vaultwarden, nicht verbunden mit Bitwarden“; keine Logos.
- Ist der Dienst aus, verschwinden Seite, Menüpunkt und Widget; kein anderer Teil des PDH fragt ihn ab.

## 10. Lohnt sich das? Etappen und Aufwand

| | Daneben installieren und verlinken | Mit Integration |
|---|---|---|
| Kennwörter speichern, teilen, Apps, Passkeys | **voll vorhanden** | gleich, kein Gewinn |
| Neue Personen | von Hand einladen **und** bestätigen | Einladung automatisch, Bestätigen bleibt |
| Ausscheiden | von Hand, leicht vergessen | **sofort, mit Nachweis und Alarm** – größter Gewinn |
| Abteilungen | von Hand | Gruppen automatisch (Beta-Risiko), Sammlungen einmal von Hand |
| Sicherung, Update, Verbund | selbst bauen; ohne das bei einem Ausfall kein Tresor | **mit dem PDH** – zweiter großer Gewinn |
| Pflege des PDH | keine | dauerhaft: Vaultwarden ändert sich oft, `/admin` ohne Zusage |

Bei wenigen Personen auf einem Einzelserver reicht Verlinken. Der Nutzen kommt aus Verbund, Sicherung und Ausscheiden.

| Etappe | Inhalt | Aufwand (verglichen mit früheren Paketen) |
|---|---|---|
| 0 Probe | Im Labor von Hand: Entnahme, PostgreSQL, Gruppen-Beta, Import, `/admin`, Apps am eigenen Zertifikat. Danach „bauen“ oder „nur verlinken“ | klein, ohne PDH-Code |
| 1 Dienst | Agent (Einrichten, Update, Rückfall), nginx und Zertifikat, Sicherung, Protokolle, Karte, Rechte, „Kennwörter“ mit Link | groß (wie Valkey plus Teile der Dienst-Updates) |
| 2 Verbund | Schalter in `pdh-ha`, Spiegelquelle, Versionsmerker, Wiederaufbau; Probe mit Rollentausch | mittel bis groß, heikelster Teil |
| 3 Personen | Einladen, Sperren beim Ausscheiden, Gruppen, offene Bestätigungen, Widget, Handbuch | mittel (Muster `nextcloud_sync.go`) |
| 4 später | Anmeldung über das PDH, Handy-Push, Auswertung der Tresor-Ereignisse | je eigener Entwurf |

Auf `pipi` erst nach bestandenem Rollentausch und einer **geprobten Rücksicherung** im Testverbund. Echte Kennwörter erst danach eintragen.

## 11. Fragen an den Anwender

1. **Umfang:** Erst die Probe (Etappe 0) und danach 1–3, oder nur daneben installieren und verlinken? **Empfehlung: Probe, dann 1–3.**
2. **Erreichbarkeit:** Nur Heimnetz und Tailnet, oder auch über Cloudflare aus dem Internet? **Empfehlung: nur Heimnetz und Tailnet**;
   Handys unterwegs über Tailscale, Lesen geht in der entsperrten App auch ohne Verbindung.
3. **Wer darf alle Abteilungs-Kennwörter sehen?** Eine Organisation (zwei bis drei Tresor-Verwalter sehen alles, wenig Pflege) oder je
   Abteilung eine eigene (streng getrennt, je Abteilung eigene Verwalter und Bestätigungen)? **Empfehlung: eine Organisation.**
4. **Vergessenes Master-Kennwort:** Kontowiederherstellung durch Verwalter freiwillig, für alle Pflicht, oder gar nicht? Sie öffnet auch den
   persönlichen Tresor. **Empfehlung: freiwillig**, dazu Notfallzugang erlauben und beim Einrichten darauf hinweisen.
5. **Nach dem Ausscheiden:** gesperrtes Konto samt persönlichem Tresor wie lange behalten? **Empfehlung: 90 Tage, dann Erinnerung an den
   Bereichsadministrator; gelöscht wird nur von Hand.**

## 12. Quellen (abgerufen 29.12.2026)

V = `https://github.com/dani-garcia/vaultwarden`, W = `V/wiki`, B = `https://bitwarden.com/help`.
[Q1] V/blob/main/THREAT_MODEL.md · [Q2] V/releases (1.38.0, 1.37.5, 1.37.4) · [Q3] V/blob/main/LICENSE.txt · [Q4] V#readme ·
[Q5] https://github.com/bitwarden/server/blob/main/TRADEMARK_GUIDELINES.md · [Q6] W/Audits · [Q7] W/Pre-built-binaries, W/Building-binary ·
[Q8] W/Third-party-packages, https://github.com/dionysius/vaultwarden-deb/releases · [Q9] W/Using-the-PostgreSQL-Backend ·
[Q10] W/Backing-up-your-vault · [Q11] W/Using-an-alternate-base-dir, W/Hardening-Guide · [Q12] W/Enabling-WebSocket-notifications ·
[Q13] W/Enabling-Mobile-Client-push-notification · [Q14] B/login-with-passkeys/ · [Q15] B/change-client-environment/ ·
[Q16] B/configure-clients-selfhost/ · [Q17] https://www.gnu.org/licenses/gpl-faq.html · [Q18] B/automatic-confirmation/ ·
[Q19] V/tree/main/src (Commit 967a1c78) · [Q20] B/public-api/ · [Q21] V/blob/main/.env.template ·
[Q22] W/Enabling-SSO-support-using-OpenId-Connect · [Q23] B/about-trusted-devices/ · [Q24] V/blob/main/.github/workflows/release.yml ·
[Q25] W/Setup-as-a-systemd-service · [Q26] B/using-bitwarden-offline/ · [Q27] B/forgot-master-password/ · [Q28] B/emergency-access/ ·
[Q29] B/account-recovery/. Bitwardens Hilfe beschreibt Bitwardens eigenen Server; für Vaultwarden gilt im Zweifel der Quelltext.
