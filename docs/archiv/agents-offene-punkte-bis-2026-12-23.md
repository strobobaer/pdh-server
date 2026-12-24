## Stand und offene Punkte (bereinigt 23.12.2026, 0.82.367 auf main)

Der ausführliche Verlauf aller Pakete bis 0.82.279 (Entscheidungen des Anwenders im Wortlaut, Prüfergebnisse,
bekannte Grenzen, geparkte Kleinbefunde) steht unverändert in
`docs/archiv/agents-offene-punkte-bis-2026-12-19.md`. **Nur nachschlagen**, wenn ein Thema bearbeitet wird
(z. B. `grep -n "Zeiterfassung" docs/archiv/agents-offene-punkte-bis-2026-12-19.md`). Neue Pakete erhalten hier nur
einen kurzen Eintrag (Version, Merge, was offen ist); den Rest in ein Ledger unter `.superpowers/sdd/` oder
`docs/superpowers/notes/`. Erledigtes sofort streichen, nicht stehen lassen.

### Stand der Umgebungen

- **Stand 23.12.2026:** `main` = 0.82.367 (Merge 5356dbdd, gepusht), Testverbund aus, **keine Browserabnahme** der Pakete ab 0.82.302
  (Anwender stößt sie selbst an, wenn „alles steht und wieder läuft“). Seit 0.82.342 gemergt: Designer Pakete 1–6 (0.82.345/350/353/355/356/358,
  Entwurf `2026-12-22-folien-designer-design.md`), Messenger Grundlage und Telegram M1 (346/347), Mail-Eingang E0/E1 (351/352),
  Widget „Aktuelle Vorgänge“ (354), Vorgangsnummer (360, Migration 447, `internal/core/vorgnr`), Grafana-Widget (362), Startseite je
  Abteilung (363, Migration 448), Leitstand-Baustein „Dashboard“ (364, Migration 449), Dringendes oben (366, `internal/core/urgency`),
  Logo je Abgleich-Profil (367, Migration 450). Einzelheiten, Grenzen, Folgepunkte und die verschobenen Einträge bis 0.82.342:
  `docs/superpowers/notes/2026-12-23-stand-0-82-367.md`.
- **Designer Paket 6 (0.82.358):** Alte Editoren, Rückfall-Schalter und `label_templates` bleiben, bis der Anwender nach der Browserabnahme
  das Entfernen freigibt.
- **Designer-Umwandlungspaket (0.82.376, Branch `designer-umwandlung`, lokal):** Übernahme wandelt jetzt auch mehrere Master (alle Seiten nutzen
  einen), Firmenvorlagen mit Sperren ohne Ableitung und Plan/Mail ohne Angaben um; scheitert der Gleichheitsnachweis, bietet die Karte „Trotzdem
  umwandeln (Vorschau)“ mit Bestätigung. Bleiben im alten Weg: Ableitungen, Seiten mit verschiedenen Mastern, gesperrte Firmenvorlage mit
  Ableitungen, Revision in Prüfung. Offen: Browserabnahme der Karte, Designer mit Sperranzeige/Basisauflösung für Ableitungen.
- **Beauftragt, in eigenen Zweigen (VERSION-Zuteilung):** 0.82.368 Stammseiten im Rastermodus (`stamm-raster`), 0.82.369 Telegram M2 + QR-Code
  „Meine Kanäle“ (`telegram-m2`; nur Telegram, WhatsApp wird nicht gebaut), 0.82.370 Datennetz: nicht verbundene Server löschen
  (`datennetz-loeschen`), 0.82.371 Designer vervollständigen (`designer-voll`), 0.82.372 Aufklappteile überall (`aufklapp-alle`),
  0.82.373 Grafana Bereichs-Dashboards G1 (`grafana-g1`). Danach: Mail-Eingang E2, Handbuch-Skizzen (Kartenreihe, Designer-Menüband).

- `main` = 0.82.293 (Merge `91bcb237`, gepusht 19.12.2026). Testverbund (`pdh` 10.10.0.14, `pdh-server` 10.10.0.17, Zeuge): beide Server
  0.82.292, Migration 425, **VMs aus** (Anwender schaltet sie zum Testen ab); Verbund-Update auf 0.82.293 und Browserabnahme (Karte
  „Zwischenspeicher“) stehen aus, sobald sie laufen. **10.10.0.202 steht auf 0.82.292** (Anwender hat es eingespielt), Valkey dort
  auf Debian 13 installiert (8.1.1), Zustand „aus“.
- **Umzug 202 (Plan 19.12.2026):** Endziel Firmenserver mit Hyper-V, `/srv/pdh-nas` als eigene Freigabe (Dateiserver/NAS); Generalprobe auf
  dem MiniWin (Ubuntu-VM, interner Switch, `scripts/new-pdh-hyperv-vm.ps1`, Restore mit `pdh-restore.sh` aus dem Ausfallschutz).
  Die Sicherung liegt bisher **auf 202 selbst** (`/srv/pdh-nas/PDH-Ausfallschutz`); Kopie nach MiniWin (`D:\pdh-nas-sync`) läuft.
- **Umzug auf `pipi` (Stand 20.12.2026):** Neue VM `pipi` = 10.10.0.3 (Ubuntu 26.04, PG 18, PDH in `/opt/pdh`, 0.82.294) hat 202
  abgelöst: PDH, n8n, Nextcloud (mit Collabora, Valkey, ClamAV), Gitea (Unterpfad `https://pdh.strobl-home.net/git/`, Port 3001,
  nginx-Snippet `/etc/nginx/snippets/pdh-git.conf`; Grafana belegt 3000), Firewall (`pdh-firewall.sh`, LAN 10.10.0/10/20 + Tailnet),
  Tunnel nur noch auf `pipi` (`cloudflared` auf 202 aus). Sicherung: Netzlaufwerk `pdh-nas` → MiniWin `\\10.10.0.130\pdh-pipi`
  (`/mnt/pdh/pdhnas`, Ausfallschutz-Dateiabgleich lief nach dem Neustart neu an, Abschluss offen). Offen: Halle-Verbindungen auf
  `10.10.0.3:1898` umstellen, `/var/tmp/apps-neu` und `~/umzug` aufräumen, `git.strobl-home.net` auf 202 abschalten oder umleiten,
  Gitea-SSH-Domain, n8n-Daten mit externer Datenbank (Update nur von Hand). 202 bleibt als Rückweg gestoppt (nur der Anwender ändert dort).
- **VM-Umzug (0.82.297):** `scripts/export-pdh-vm.ps1` / `import-pdh-vm.ps1` (USB-Laufwerk, alte oder neue IP, nur von Hand),
  Handbuch Kapitel „Ausfallschutz“; nicht auf echtem Hyper-V getestet. Folgepunkt: Anzeige „letzte VM-Sicherung“ im PDH.
- **Zusatzdienste selbst aktualisieren (0.82.296):** Knopf + Haken (Vorgabe aus), Recht `system.service_update_run`, Migration 426.
  Nicht auf einem echten Server abgenommen (Verbundtest wartet, bis der Verbund läuft). Folgepunkte aus der Codex-Prüfung:
  Skripte aus der Arbeitskopie laufen als Root (Vertrauensquelle `git HEAD`), Compose-Projekt aus Container-Labels,
  Namen laufender Einheiten nur im Arbeitsspeicher, vollständige Mount-Inventur bei geteilten Pfaden, Zielversion bei beweglichen Tags.
- **Stand 20.12.2026 (spät):** `pipi` läuft auf 0.82.299; auf `main` zusätzlich 0.82.298 (Gitea im Ausfallschutz), 0.82.299
  (`scripts/setup-pdh-server.ps1`: Windows Server mit Hyper-V und vier Freigaben `Datensicherung`, `Daten`, `Dokumentenablage`,
  `Import_Export`), 0.82.300 (n8n mit lokaler Postgres-Datenbank: Sicherung und Rückspielen im Zusatzdienste-Update) und 0.82.301
  (Hintergrundbild der Anmeldeseite). Pläne des Anwenders: 202 wird ein Windows Server (Testversion 180 Tage, 1,9-TB-Platte:
  C 150 GB, D 450 GB VM, E Rest) nur mit der PDH-VM und den Freigaben; Umzug der VM per USB-Export (430 GB), danach Rücksicherungsprobe
  auf MiniWin; zweites Sicherungsziel bleibt Pflicht. Neu gewünscht, Entwurf bestätigt (Frage 1 offen): Willkommensklang nach der
  Anmeldung und Störungsklang bei neuer Störung, je Benutzer ein-/ausschaltbar (Vorgabe Willkommen an, Störung aus).
- **Folgepunkte n8n-Datenbank-Sicherung (Codex-Prüfung):** zwei PostgreSQL-Cluster auf demselben Port (Endpunkt der Befehle nicht an
  den des Containers gebunden), Datenbank zwischen Sicherung und Rückfall ausgetauscht, Stoppnachweis nur als Momentaufnahme (von Hand
  gestartete Compose-Sitzung), gemischtes Schema nach `--clean`, keine Platzprüfung für den Dump. Voraussetzung im Handbuch: ein Cluster.
- 10.10.0.202: 0.82.282 – Einspielen nur der Anwender, mit Sicherung.
- **Abteilungsgrenze Paket A (0.82.303, Branch abt-a, lokal):** Probelauf meldet Listen/Live-Verbindungen mit Zugangsweg; Schalter in Verwaltung → Security (Recht `system.admin_home_switch`, Migration 428, Kennwort nötig); Ersteinstellung „aus“, bestehende Installationen „report“. Folgepunkte der Liste „vor dem Einschalten“ bleiben.
- **Anlagen-Scan Teil C (0.82.309, Branch scan-c, lokal):** Widget „Scannen“ → `/a/<id>?scan=1` mit Auswahl Kommentar / Fertigmelden / Neu (`scan_widget.go`, `pdh-scan.js`, kurze Meldung `POST /a/{id}/report`); strenge Fertigmelde-Regel jetzt auch auf der Tafel (`workMoveOne`) und an `/api/v1/(faults|tickets)/{id}/(resolve|status)` (`permissionGate`); automatische Abmeldung (`/logout?auto=1`) hält ein gemerktes Gerät an statt es zu vergessen. Offen: App-Scan (`/api/app/v1/scan`) kennt `?scan=1` noch nicht, Browser-Abnahme der Karte in Fiori/Fluent hell/dunkel, IT-Assets zeigen die Auswahl nicht (nur Anlagen), ein angehaltenes Gerät wird nur durch Karte/SSO wieder angeschaltet (Kennwort-Anmeldung legt ein neues an).
- Seit 19.12.2026 gemergt: 0.82.283 D9b Ausfüllseite, 0.82.285 Netz-intern (Automatik „eigenes Netz innen“, UniFi/Omada-Übernahme),
  0.82.286 IP-Adressen des Servers bearbeiten (im Verbund nur am passiven Server, DHCP im Verbund gesperrt; **Abnahme nur am
  passiven Testserver**: echtes netplan/DHCP, Wecker-Rückfall, `arping`, Rollentausch/Update während eines Auftrags),
  0.82.287 D9b-Korrekturen (Migration 424), 0.82.288 Abteilungsgrenze des Administrators (`rights.admin_home` bleibt „nur melden“).
- **Folgepunkte vor dem Einschalten von `rights.admin_home` (Pflicht):** Inhaltsprüfung der Schnittstelle am endgültigen Ziel statt
  am Eingang; Leitstand, App und Export mit je einem erlaubten und einem fremden Datensatz testen; Live-Verbindungen (Chat,
  Explorer, HMI, Terminal-Ereignisse) werden nach dem Aufbau nicht neu geprüft; eigene Zeitbuchungen an fremden Anlagen sind in der
  Eigenansicht sichtbar (Festlegung nötig); Benutzerspeicherung mit Sitzungssperre statt gleicher Transaktion; weitere Stellen mit
  Recht „überall“ ohne Datensatz (Inventurkampagne-Empfänger, leere Auswahl, Einstellungsseiten); Kennwortfelder der
  Abteilungsformulare und Entsperr-Seite im Browser ansehen; Test-Fixture soll `auth_auto_nets` zurücksetzen.
- **Folgepunkte Server-IP:** Eigentümer-Reservierung der HA-Wartung (`pdh-ha maintenance` kennt nur an/aus, gleichzeitiger
  Rollentausch/Update/zweiter Auftrag am Partner nicht ausgeschlossen); harte Sperre der Bestätigung bei DNS-Fehler; vollständige
  netplan-Hierarchie (`/lib`, `/run`) in der Vorzustandskopie; Policy-Routing nur Hauptroutentabelle bei Netz-intern.
- **Folgepunkte Ausfüllformulare:** Browser-Regressionstest Unterschrift + verzögerter Autosave. (D9c, 0.82.289: erledigt –
  `formMayFile` folgt `apiAttachmentView`, Foto-Versuche zählen je Datei, Seiten-Rendering mit echten Vorlagen im Test
  `TestFormPagesRenderIntegration`.) Ablage/Versand bei Abgabe läuft über das Ereignis `form_submitted` im Auslöser-Modul
  (`forms_deliver.go`, Regeln unter Verwaltung → Protokolle → Trigger); Ziele Netzlaufwerk, Mail, Drucker – kein neues Recht.
- **Zeuge zieht nicht nach – Ursache gefunden (0.82.293):** Dem Bau-Rezept `deploy/ha-witness/Dockerfile` fehlte `COPY pkg/datakey`
  (`TestDockerfileCopiesAllPdhHaPackages` war rot); behoben, **noch nicht auf dem Zeugen geprüft** (Abnahme: nach dem Verbund-Update
  meldet der Zeuge die neue Version). Ältere Beobachtung (19.12.2026): `pdh-ha-witness-witness-1` meldet 0.82.267, obwohl beide Server auf 0.82.288 stehen; im Protokoll
  des Helfers `pdh-ha-witness-updater-1` stehen Aufbauten „Zeuge wird von … gebracht“ nur bis 10.12.2026, heute nur „Alter Stand
  39520b1d… wieder aufgebaut“ (10:34). Der Zeuge sieht beide Server und die Amtszeit stimmt (307) – Ursache des Stillstands des
  Helfers klären (Updater-Skript im Verbund-Update, Quelle des Soll-Commits).
- **Valkey (0.82.293 vollendet, bewusst ohne Verbraucher):** Leeren nach Wiederherstellung, Läufer-Namensraum (kopierte Datenbank teilt nichts), `/health` nur ein Wort; Begründung und Folgepunkte in `docs/superpowers/notes/2026-12-19-valkey-fertig.md`. Debian 13 (Valkey 8.1.1) belegt. Ältere Beschreibung (0.82.290): Entwurf `docs/superpowers/specs/2026-12-19-valkey-zwischenspeicher-design.md`. Gebaut:
  `internal/core/cache` (eigener RESP2-Client, zufällige Bereichs-Kennzeichen, 80 ms, Schutzschalter), Reiter „Zwischenspeicher“
  in den Server-Einstellungen, Installation als eigene Einheit `valkey-pdh` über den Update-Agenten (Unix-Socket, ACL), Feld
  `valkey` in `/health`. **Dauerregel: nie Berechtigungsentscheidungen im Cache** (Freigaben, Dateisicht, Netze – Codex hat die
  Vertrauensgrenze mehrfach beanstandet; Wächter `TestNoPermissionDecisionsInCache`). Verbraucher gibt es noch keine – Nutzung
  für unkritische Daten folgt. Abnahme offen: `apt-cache policy valkey-server` auf .14/.17/.202 (202 nur mit dem Anwender),
  Skript und Socket auf einem echten Ubuntu (Zugriff des Benutzers `pdh` erst nach PDH-Neustart), TLS-Gegenstelle, Browser.
  Folgepunkte: kopierte Datenbank mit derselben Installationskennung an einem gemeinsamen externen Valkey; Schutz von `/health`.
- Auf `main` seit 19.12.2026: 0.82.280 Rechte-Hierarchie (`rights.hierarchy`) und Abteilungssicht des Administrators
  (`rights.admin_home`) – **beide Schalter stehen auf „nur melden“**, wirken also noch nicht; Umschalten nur in der
  Datenbank nach Auswertung des Server-Protokolls („Rechte-Hierarchie: würde neu erlauben“, „Stammabteilung: würde nach
  dem Kennwort fragen“) und mit Freigabe des Anwenders; 0.82.281 Sicherheitspaket 8 (Skript-Regel mit Nonce nur melden,
  `security.csp_script_mode`); 0.82.282 D9a Ausfüllformulare (Modell und Editor, Art `form.fill`, Seite `/forms`).
- Als Nächstes: D9d (Terminal, Offline). D9c (Ablage und Versand bei Abgabe, 0.82.289) ist gemergt; Folgepunkte: Mischbetrieb alter
  Worker mit offenen Formularereignissen, Storno während des Versands, Symlinks im Netzlaufwerk.
- Entschieden 19.12.2026: Die Abteilungssicht des Administrators wird eine **echte Sicherheitsgrenze** (Folgepaket:
  Schnittstelle `/api/v1`, KI-Zugang, Schreibwege, Lager/Messmittel, Schutz der eigenen Stammabteilung); offene Punkte der
  Rechte-Hierarchie: Investitionen (K5), `printers.manage ⇒ printers.use` bestätigen (K7), Terminal-Rolle und
  `inventory.book ⇒ inventory.view` vor „an“ ansehen (K8), Last des Gates (K10), Teilpaket „Aufräumen“.

### Wartet auf den Anwender

1. **10.10.0.202 auf 0.82.279 bringen** (mit Sicherung). Vorher lesend prüfen: Rollen mit `terminal.slides.edit` nur in
   einer Abteilung; Relais ohne TLS mit Anmeldung; Loopback-Ziele von Webhooks/Druckern (gehen nicht mehr);
   `security.csp_mode`; `PDH_NEXTCLOUD_BASEURL`; relative Importpfade
   (`SELECT id,name,config->>'file_path',config->>'source_path' FROM import_export_connections WHERE coalesce(config->>'file_path',config->>'source_path','') !~ '^/';`);
   Rollen mit `hmi.manage`; SSO-Vormerkungen (Migration 410 löscht sie bei Einzelrecht `labels.design`); Einzelverbote von
   `protocols.send` (0.82.244 bildet es auf `forms.release` ab); Fremdprogramme an der Lager-Schnittstelle (brauchen ein
   Lager-Recht); `SHOW default_transaction_isolation;` (muss `read committed` sein); Zeiten: mehrere laufende
   (`SELECT count(*) FILTER (WHERE n > 1), count(*) FILTER (WHERE alt) FROM (SELECT user_id, count(*) n, bool_or(started_at < now() - interval '18 hours') alt FROM time_entries WHERE ended_at IS NULL GROUP BY user_id) x;`).
   Nach dem Update: Update-Agent einmal mit `sudo ./install-update-agent.sh` einrichten (`scripts/pdh-nachziehen.sh` hilft),
   `/usr/local/sbin/pdh-os-update` kommt von selbst (Version 3); nginx-WebSockets für Grafana-Live
   (`scripts/configure-pdh-nginx-websockets.sh`), `client_max_body_size 64m`, `osslsigncode` für den Bildschirmschoner;
   Tunnel-Zeile MQTT im Cloudflare-Tunnel; „Auf alle bisherigen Importe anwenden“ (erst Vorschau); alten KI-Schlüssel
   zurückziehen; Vorgabewert „Stillstand Geplant“ im Profil „Instandhaltung“ prüfen.
2. **`/uploads` auf „durchsetzen“ schalten** (Sicherheitspaket 7, Vorgabe „Nur melden“): einige Tage die Zähler auf
   Verwaltung → Security lesen (ohne Anmeldung, ohne Sicht, verwaist, nicht prüfbar); danach Cloudflare-Cache leeren, keine
   Cache-Regel für `/uploads`, in nginx kein eigenes `location /uploads`. Notbremse:
   `UPDATE app_settings SET value='off' WHERE key='security.uploads_mode';` (wirkt nach höchstens 10 s).
3. **Entscheidungen:**
   - Lösungsverlauf länger als die Fremdspalte: Vorschlag, die ältesten weglassen (bisher geht die neueste zuerst verloren).
   - Kommentar-Import: soll „Schreiben erlaubt“ an der Verbindung dafür entfallen?
   - Papierkorb am Ticket (`hx-delete="/tickets/{id}"` ohne Route): entfernen oder Löschen für `tickets.admin`?
   - Kennzeichen „Rüsten“ im Anlagenkopf ohne `setup.view` sichtbar lassen oder an das Recht binden?
   - Zeiterfassung: die Vorschläge F1–F5 (Entwurf Regelarbeitszeit 13.6) sind nicht beantwortet.
   - Vorgänge-Liste mit Detail (Entwurf `2026-11-26-vorgaenge-liste-detail-design.md`): Fragen A–C offen.
   - Projektmodus: unsichtbar oder Vermerk „Im Bau“? Wird B2 gebaut (Schalter sichtbar, Wartungspläne ruhen, Übergabe mit Grund)?
   - Veröffentlichung: Lizenzfragen, Markenprüfung „Pulse Data Hub“, private Domain in 29 Dateien.
4. **Seit 23.12.2026 offen (Einzelheiten im Ledger 2026-12-23):** Browserabnahme ab 0.82.302 (Anwender stößt sie an); `pipi` (10.10.0.3) auf die aktuelle Version bringen; Zertifikat `cloud.strobl-home.net` auf `pipi` (kein 443-Eintrag in nginx, Origin auf 8436: A internen DNS-Eintrag löschen oder B nginx-Eintrag + Zertifikat); Grafana-Zugang des Anwenders ohne Zugriff (Ursache unklar); Telegram-Bot-Token unter Verwaltung → Messenger und Bild per @BotFather `/setuserpic`; Mail-Eingang einrichten; Datenschutzbeauftragte/Betriebsrat vor echtem Telegram-/Mail-Einsatz und vor Personenauswertungen in Grafana; leere Ordner (`D:\pdh-pgadmin-sso` u. a.) von Hand löschen.
5. **Nummern:** 0.90.0 vergibt nur der Anwender.

### Geplante Pakete (Reihenfolge)

1. Rechte-Hierarchie + Abteilungssicht des Administrators (0.82.280, im Bau; danach unabhängige Prüfung, Merge,
   Verbund-Update, Browserabnahme).
2. Ansichtsrechte mit Abteilungsebene (Entwurf bestätigt, baut auf 1 auf; Detailseiten der Vorgänge prüfen heute kein
   Ansichtsrecht).
3. D9 Ausfüllformulare (zuerst Kurzentwurf, Anwender bestätigt); D2-Rest (Wiederholbereiche, mehrere Seitenarten im Druck).
4. Sicherheitspaket 8: Word-/Excel-Vorschau bereinigen, `script-src` mit Nonce, Rest des Audits (Benutzerverwalter →
   Systembenutzer, `middleware.Auth` ohne Aktiv-Prüfung, Bearer-Weg von `/uploads` ohne Terminal-Sitzungsprüfung,
   Cache-Control im Modus „aus“, `http.ServeFile` in `InventoryScanFile`).
5. KI-Connector Teile 2–7 (Entwurf `2026-12-05-mcp-connector-schreiben-design.md`), Messenger M2 (0.82.369, nur Telegram),
   Grafana-Bereichs-Dashboards G1 (0.82.373), Mail-Eingang E2.
6. Weitere Ausbaustufen: Projektmodus B2, Meilensteine Paket 3, Zuständige Paket 2, Betriebsmittel Teil 2–4,
   Rückgabedatum Betriebsmittelausgabe, Anlagen-Stückliste, ESPPDH-Vorlagen für Messaufgaben, Rechtskataster
   (Wissen), Protokollierung Stufe 2–4, Messwert-Import, SSH im Verbund, Copilot schlägt Energie-Fassungen vor,
   Folien wie PowerPoint (0.90.x).

