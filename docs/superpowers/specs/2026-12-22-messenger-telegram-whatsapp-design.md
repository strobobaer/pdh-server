# Messenger-Anbindung: Telegram und WhatsApp (Entwurf)

Stand 22.12.2026, Branch `entwurf-messenger` ab `main` 0.82.334. Nur Entwurf: kein Code, keine Migration, nichts ausgeführt.
Umfang vom Anwender bestätigt (12.12.2026: „der Rest passt“ zu meinem Vorschlag; 22.12.2026: „baue noch parallel die WhatsApp und Telegramm Anbindung“).
Was ich im Code nicht belegen konnte, steht als **Annahme** oder „zu prüfen“. Zugangsdaten wurden nicht gelesen.

## 1. Ziel und Umfang

**Ziel:** Ein weiterer Kanal neben Web-Push, Chat und E-Mail – für **alle Benutzer, intern wie extern**, auch Zeitarbeitskräfte ohne E-Mail-Adresse.
Erst Telegram, danach WhatsApp **auf derselben Grundlage** (eine Kanal-Schnittstelle, zwei Anbieter).

- **Stufe 1 – Benachrichtigen:** Kurzhinweis mit Link, wenn z. B. eine Störung/ein Ticket zugewiesen wird, eine Frist ansteht oder eine Meldung auf Antwort wartet.
- **Stufe 2 – Melden und antworten:** per Chat eine Störung oder ein Ticket melden, auf einen Hinweis antworten (wird Kommentar), den Status eines Vorgangs abfragen.
- **Kopplung** per Einmal-Code. Rechte und Abteilung des gekoppelten Kontos gelten unverändert. Die Kopplung endet mit Einsatzende oder Sperre des Kontos.
  Jede Person kann ihre Kopplung selbst lösen, ein Administrator kann sie sperren.
- **Nur Kurzhinweise mit Link, keine sensiblen Texte** in Nachrichten (Abschnitt 6).

**Nicht dazugehörig:** Gruppenchats/Kanäle von Telegram oder WhatsApp, Anrufe, Sprachnachrichten und Bilder als Meldungsanhang (spätere Stufe 3), Freitext-Gespräche mit dem Copilot,
Werbe-/Massenversand, Kontakte außerhalb des PDH (Kunden, Lieferanten), inoffizielle WhatsApp-Wege, Signal/Teams/Threema. Zugriff auf Dokumente, Zeiten, Lager oder Personendaten per Chat gibt es nicht.

## 2. Bestand im PDH (belegt)

| Thema | Bestand | Fundstelle |
|---|---|---|
| Web-Push mit Alarm-Wiederholung | VAPID-Schlüssel, Abonnements, Empfänger über Gruppen, Läufer `StartPushNotifier`/`runPush`/`pushNewRecords` | `internal/web/push.go`, `webpush.go` |
| Chat-Hinweise | `systemNotify` schreibt je Person eine Direktnachricht des Systembenutzers (`pdhSystemUserID`) | `internal/web/pdh_system.go` |
| E-Mail-Hinweise | Schalter `users.mail_notifications` (Migration 124), Konten ohne Adresse werden übersprungen | `internal/web/user_mail.go` |
| Auslöser „neu angelegt“ | Datenbank-Trigger füllen `record_change_queue` (Migration 106); Auswertung im Läufer | `migrations/106_record_created_notify.up.sql` |
| Fachliche Hinweise | `notifyMaintAssigned`, `notifyUnassigned`, `notifyObligationOrder` u. a. – **je Stelle von Hand** aufgerufen, keine zentrale Kanalwahl | `maintenance_notify.go`, `assignees_web.go`, `obligation_orders.go` |
| Auslöser-Modul (Regeln, Ziele Netzlaufwerk/Mail/Drucker) | Ereignis `form_submitted`, Regeln unter Verwaltung → Protokolle → Trigger | `forms_deliver.go` |
| Zeitarbeitskräfte | `users.is_external`, `agency_name`, `valid_until` (Einsatzende), `login_mode`, E-Mail darf `NULL` sein | `migrations/281_external_users.up.sql`, CHANGELOG 0.82.169 |
| Karten/Einmal-Codes | Karten je Person (`user_cards`, Recht `people.cards.add`); **Terminal-Kopplung per Einmalcode** mit Fehlversuch-Bremse (`failLimiter`, IPv6 auf /64 gekürzt) | `internal/web/user_cards.go`, `terminal_pair_api.go` |
| Wege ohne Anmeldung | `/api/terminal/v1/pair`, Kurzmeldung `POST /a/{id}/report` (Gast-Scan), Mail-Brücke nur Loopback | `terminal_pair_api.go`, `handler.go`, `mail_bridge.go` |
| Verschlüsselte Einstellungen | Geheimnisse in `app_settings` im Format v1/v2 aus `PDH_SETTINGS_KEY` (Unterschlüssel je Zweck, `pkg/datakey`); Umschreiben unter „Datenschlüssel“ | `secret_rewrite.go` |
| Ausgehende Anfragen | Schutz vor Anfragefälschung (SSRF): `newOutboundClient(outboundPublic …)`, nur öffentliche Ziele | `outbound_guard.go` |
| Schnittstelle | `/api/v1` mit Pflichtregel je schreibendem Weg (`gateRules`, `apiV1OpenWrites`), Meldung anlegen über `CreateFault` | `perm_gate.go`, `handler.go` |
| Rechte | Hierarchie (`internal/core/rbac/hierarchy.go`), Bereichsrechte `bereich.*` (`area_rights.go`), Abteilung über `hasPermRec`, Stammabteilung des Administrators (`admin_home_gate.go`) | siehe AGENTS.md |
| Nicht vorhanden | **Kein** Telegram/WhatsApp-Code, **kein** Webhook-Empfang für Fremddienste mit Signaturprüfung, **keine** zentrale Kanalwahl je Person und Ereignisart (Push-Gruppen sind je Vorgangsart global eingestellt, `pushSettings`) | Suche im Quelltext |

**Schlussfolgerung:** Für die Zustellung gibt es kein gemeinsames Fundament (jede Stelle ruft Chat/Mail/Push einzeln). Dieses Paket braucht daher eine kleine zentrale
Verteilung („Kanalwahl je Person“), in die sich Chat, Mail, Push und die Messenger einreihen. **Annahme:** Bestehende Stellen werden nicht alle umgebaut; zuerst hängen sich nur die
Ereignisse an, die heute schon Push-Alarm oder Chat-Hinweis auslösen (Zuweisung, neue Störung/Ticket, Wartung fällig, Antwort auf Meldung). Weitere folgen später.

## 3. Telegram

**Bot-API** (`https://api.telegram.org/bot<TOKEN>/…`), ein Bot je Betrieb, Token vom „BotFather“. Nur ausgehende HTTPS-Anfragen – im LAN kein Problem.

**Empfangsweg – BESCHLOSSEN (Anwender 22.12.2026, „die sicherere Variante“): Long-Polling (`getUpdates`).**

| Sicherheitsabwägung | Polling (beschlossen) | Webhook |
|---|---|---|
| Öffentlicher Eingang | keiner, nur ausgehende HTTPS-Verbindung zu `api.telegram.org` | öffentlicher Pfad nötig (Tunnel/Firewall) |
| Anonyme Angriffsfläche | keine: nichts kann das PDH von außen ansprechen | jeder kann den Pfad aufrufen; Schutz nur durch Secret-Token-Kopfzeile, Größen- und Ratenbegrenzung |
| Fälschung von Nachrichten | Telegram liefert nur über die TLS-Verbindung mit dem Bot-Token | Prüfung `X-Telegram-Bot-Api-Secret-Token` nötig, bei Fehler Missbrauch möglich |
| Verbund | nur der aktive Server fragt ab, Offset in der Datenbank | beide Server nehmen an, nur der aktive verarbeitet |
| Nachteil | Verzögerung bis zu wenigen Sekunden, Dauerverbindung | keiner für die Sicherheit, aber mehr Betrieb |

Webhook für Telegram wird nicht gebaut. Der Abschnitt darunter bleibt nur als Begründung.
- Polling braucht **keinen öffentlichen Weg**; der Server ist im LAN/hinter dem Cloudflare-Tunnel nur teilweise von außen erreichbar. Kein neuer Eingang ohne Anmeldung nötig – das ist sicherheitlich der größte Gewinn.
- Im Verbund fragt **nur der aktive Server** ab (wie die übrigen Läufer; **zu prüfen:** Muster der Läufersperre im Verbund, z. B. wie `StartPushNotifier` auf dem Spiegelserver ruht). Offset (`update_id`) in der Datenbank → nach Rollentausch nichts doppelt.
- Webhook (`setWebhook`) nur, wenn ein öffentlicher HTTPS-Weg schon besteht: Prüfung der Kopfzeile `X-Telegram-Bot-Api-Secret-Token` (zufällig, in der Ablage), Konstantzeit-Vergleich, höchstens 1 MB Rumpf. Nicht in der ersten Fassung.

**Bot-Token:** verschlüsselt in der Einstellungsablage (`app_settings`, v2-Format, Zweck „messenger“), nie angezeigt oder protokolliert, nur überschreibbar. „Verbindung prüfen“ ruft `getMe`.
Aufrufe laufen über den öffentlichen Ausgangs-Client (`outbound_guard.go`), Ziel fest `api.telegram.org`.

**Kopplung (`/start CODE`):**
1. Person öffnet „Meine Kanäle“, wählt Telegram → PDH zeigt einen **Einmal-Code** (8 Zeichen ohne Verwechslungsbuchstaben, 10 Minuten gültig) und einen Link `https://t.me/<bot>?start=<code>`.
2. Person sendet im Bot `/start CODE`. Das PDH findet den Code (nur Hash gespeichert), verknüpft `chat_id` mit dem Konto, verbraucht den Code, bestätigt im Chat und in der Oberfläche.
3. **Bremse:** nur private Chats (`chat.type = private`), je Chat höchstens 5 falsche Codes pro Stunde, danach 1 Stunde Sperre; Antwort immer gleich („Code unbekannt oder abgelaufen“).

**Befehle Stufe 2** (nur für gekoppelte, aktive Konten; sonst genau eine Antwort „Bitte im PDH koppeln“):
- `/melden` – geführt in 3 Schritten (Anlage wählen oder Anlagennummer/QR-Text eingeben, Kurztext, absenden); legt eine Störung oder ein Ticket **im Namen der Person** an. Entspricht der Kurzmeldung `AssetReportWeb`. **Annahme:** gleiche Prüfungen wie dort (Recht, Sicht auf die Anlage).
- `/status` – die eigenen offenen Vorgänge (höchstens 5, Nummer, Art, Status, Link).
- **Antwort** (Telegram-„Antworten“) auf einen Hinweis → Kommentar am Vorgang, mit Hinweis „über Telegram“ im Verlauf. Nur wenn der Hinweis diesem Konto gehörte und der Vorgang sichtbar ist.
- `/hilfe`, `/stopp` (Kopplung lösen), `/sprache`. Alles andere: eine Kurzantwort mit Befehlsliste, kein Freitext-Verarbeiten.

**Datenschutz:** Die Telegram-`chat_id` ist **personenbezogen** (Beschäftigtendaten) und wird nur für die Zustellung gespeichert; Name/Benutzername aus Telegram werden **nicht** übernommen. Beim Lösen, Sperren, Einsatzende und Löschen
des Kontos wird die `chat_id` entfernt (nicht nur markiert). Telegram selbst speichert Nachrichten auf seinen Servern (Ausland) – deshalb Kurzhinweise ohne sensible Inhalte, Hinweis in „Meine Kanäle“ und im Handbuch, Freiwilligkeit
(Pflicht zur Nutzung gibt es nicht; Betriebsrat/Datenschutz: **zu klären** vom Anwender).

**Ratenbegrenzung:** Telegram erlaubt etwa 30 Nachrichten/Sekunde insgesamt und 1/Sekunde je Chat; Versand über eine Warteschlange mit Takt, bei HTTP 429 `retry_after` einhalten. Eingehend: je Chat höchstens 20 Nachrichten/Minute, Überschuss wird verworfen (ohne Antwort).

## 4. WhatsApp

**Empfehlung: WhatsApp Business Platform (Meta Cloud API).** Das ist der einzige offizielle Weg ohne eigenen Server beim Anbieter.

- **Voraussetzungen (Anwender):** Meta-Business-Konto, verifiziertes Unternehmen, eigene Telefonnummer für die Absender-Nummer (nicht mehr in der privaten WhatsApp-App nutzbar), Zahlungsmittel.
- **24-Stunden-Fenster:** Freie Texte sind nur innerhalb von 24 Stunden nach der letzten Nachricht der Person erlaubt. Außerhalb (also fast jede Benachrichtigung) nur **vorab von Meta freigegebene Vorlagen** (Kategorie „Utility“),
  z. B. „PDH: Neue Aufgabe für Sie. Details: {{1}}“ mit Parametern. Freigabe dauert Minuten bis Tage; Texte in jeder Sprache einzeln (de/en/ro/tr/mk). Vorlagenverwaltung gehört in die Einstellungen (Name, Sprache, Text, Status).
- **Kosten:** Abrechnung je Nachricht/Konversation nach Land und Kategorie; Preise ändern sich – **zu prüfen** auf der aktuellen Meta-Preisliste vor der Entscheidung. Antworten der Person im Fenster sind meist günstiger/kostenfrei. Eine **Monatsobergrenze** im PDH (Anzahl Vorlagennachrichten) schützt vor Überraschungen.
- **Empfang nur per Webhook** (kein Polling möglich): Meta ruft eine öffentliche HTTPS-Adresse auf. Nötig sind (a) die Bestätigung beim Einrichten (`GET` mit `hub.verify_token`, `hub.challenge`) und
  (b) bei jeder Nachricht die Prüfung **`X-Hub-Signature-256`** (HMAC-SHA256 über den Roh-Rumpf mit dem App-Secret, Konstantzeit-Vergleich, Rumpf höchstens 1 MB, vor dem Parsen prüfen).
  App-Secret, Zugriffstoken (Dauer-Token der Systembenutzer-Verbindung) und Verify-Token verschlüsselt in der Ablage.
- **Öffentlicher Weg:** Ein eigener, **schmaler** Pfad, z. B. `/hooks/whatsapp`, ohne Anmeldung und ohne CSRF (die Signatur ersetzt beides), im Cloudflare-Tunnel nur dieser Pfad freigegeben (Anwender stellt das ein; Handbuch-Anleitung).
  **Annahme:** Bei der Hinzufügung wird er in der Liste der anmeldefreien Pfade und in `csrf.go` ausdrücklich eingetragen und von einem Test abgesichert (`TestAPIV1…`-ähnlicher Wächter: nur dieser eine Pfad ist offen). Im Verbund nimmt jeder Server an, aber nur der aktive verarbeitet; der passive antwortet 503, Meta wiederholt.
- **Kopplung:** Telefonnummer (E.164) wird **nicht** vom Administrator eingetragen, sondern per Einmal-Code bewiesen: PDH zeigt Code und Link `https://wa.me/<Nummer>?text=PDH+<code>`; Person sendet die Nachricht, Meta liefert Absendernummer (`wa_id`), das PDH verknüpft. Die Nummer wird verschlüsselt gespeichert und nur gekürzt angezeigt (+49 …123).
  Erste Benachrichtigung außerhalb des Fensters nur über Vorlage; die Person ist durch ihre Nachricht ohnehin im Fenster.
- **Befehle Stufe 2:** dieselben wie Telegram (`melden`, `status`, `stopp`, Antwort = Kommentar). WhatsApp-Antworten auf eine Nachricht liefern die Bezugs-ID (`context.id`) – genutzt wie Telegram-„Antworten“.

**Webhook-Absicherung WhatsApp (Meta bietet kein Polling, nur Webhook):** `X-Hub-Signature-256` vor jeder Verarbeitung (Roh-Rumpf, Konstantzeit), Verifizierungs-Token beim Einrichten, nur ein kleiner Pfad (`/hooks/whatsapp`), Rumpfgrenze 1 MB, Ratenbegrenzung je Quelle, Antworten ohne Inhalt (nur 200/403 ohne Text), Cloudflare-Regel nur für diesen Pfad (alles andere bleibt zu). **Empfehlung: WhatsApp erst nach Telegram** (M3/M4), weil es den einzigen neuen öffentlichen Eingang einführt.

**Alternativen (kurz):**
- *Twilio/MessageBird u. a. als Vermittler:* gleiche Meta-Regeln, zusätzlich Gebühren und ein weiterer Auftragsverarbeiter – nur sinnvoll, wenn der Betrieb schon Kunde ist. Nicht empfohlen als Standard.
- *WhatsApp-Business-App mit Weiterleitung / Browser-Automatisierung (z. B. Web-Bibliotheken):* verstößt gegen die Nutzungsbedingungen, Sperrrisiko der Nummer, instabil – **nicht empfehlen**.
- *Signal/Threema:* andere Zielgruppe; nicht Teil dieses Pakets, die Kanal-Schnittstelle (Abschnitt 5) macht es später möglich.

## 5. Gemeinsame Grundlage

**Kanal-Schnittstelle in Go** (Paket `internal/core/messenger`, kein Aufruf aus `web` direkt in Anbieter):
`Name()`, `Configured()`, `Send(ctx, Ziel, Nachricht) (extID, error)`, `Receive`-Übersetzer (Anbieterformat → neutrales Ereignis `Text | Antwort | Befehl | Kopplung`), `VerifyIncoming`. Telegram und WhatsApp sind je eine Umsetzung;
eine Fälschung (`fake`) dient den Tests. Die Verteilung kennt nur die Schnittstelle.

**Tabellen-Vorschlag** (Nummern erst beim Bau gegen `origin/main` prüfen, aktuell zuletzt 439):
- `messenger_channels` – ein Eintrag je Anbieter: `kind` (telegram/whatsapp), `enabled`, Verbindungsdaten verschlüsselt (Token, App-Secret, Verify-Token), Sprache, Monatsgrenze, letzter Offset (Telegram), Zustand/letzte Prüfung.
- `messenger_links` – Kopplung: `user_id`, `channel`, `address_enc` (chat_id bzw. Telefonnummer, verschlüsselt), `address_hash` (eindeutig je Kanal → keine Doppelkopplung), `state` (aktiv/gelöst/gesperrt), `locked_by`, `created_at`, `last_seen_at`, `language`.
- `messenger_codes` – Einmal-Codes: `user_id`, `channel`, `code_hash`, `expires_at`, `used_at`, Fehlversuche; alte Zeilen werden nach 24 h gelöscht.
- `messenger_prefs` – je Person, Kanal und Ereignisart `enabled` (Abschnitt 6).
- `messenger_outbox` – Ausgang: `link_id`, `event_kind`, `template`, `params` (nur Kurztext/Link-ID, nicht der Vorgangstext), `ref_type/ref_id`, `state` (neu/gesendet/fehler/aufgegeben), `attempts`, `next_try_at`, `ext_id`, `dedupe_key`. **Eindeutig** auf `(link_id, dedupe_key)` → ein Ereignis erzeugt je Kopplung höchstens eine Nachricht.
- `messenger_inbox` – Eingang: `channel`, `ext_msg_id` (**eindeutig** je Kanal → Duplikatschutz bei Wiederholungen von Telegram/Meta), `link_id`, `kind`, `state`, Zeitstempel, **kein** Volltext (nur Befehl und Verweis auf entstandenen Vorgang/Kommentar).
- `messenger_log` – Protokoll (wer koppelte/löste/sperrte, Fehler, Kosten-Zähler); keine Nachrichteninhalte.

**Zustellung:** Fachcode legt im selben Vorgang (Transaktion) wie die Änderung eine Zeile in die Outbox (so geht nichts verloren, nichts wird ohne Änderung gesendet). Ein Läufer holt fällige Zeilen mit `FOR UPDATE SKIP LOCKED`, sendet, markiert.
Wiederholung mit wachsendem Abstand (1, 5, 15 Minuten, 1 h, 6 h), nach 6 Versuchen oder 24 h „aufgegeben“ und im Protokoll sichtbar. Anbieterfehler „Chat gesperrt/Bot blockiert/Nummer ungültig“ lösen die Kopplung (Zustand `gesperrt`), damit nicht ewig gesendet wird, und benachrichtigen die Person auf den anderen Kanälen.
Läufer nur auf dem aktiven Server (Verbund), Wartungssperre und Spiegelserver senden nichts.

**Idempotenz:** `dedupe_key` (Ereignisart + Vorgang + Version), `ext_msg_id` beim Empfang, Telegram-Offset erst nach Verarbeitung. Wiederholte Meta-Aufrufe liefern 200 ohne neue Wirkung.

**Abschalten je Kanal:** Schalter `enabled` je Anbieter. Aus = Läufer ruht, Webhook antwortet 404/503, Kopplungen bleiben, Outbox wird nicht gesendet (Zeilen bleiben 24 h, danach „aufgegeben“). Das PDH läuft ohne Messenger unverändert (Zusatzfunktion).

## 5a. Einrichtungsassistent im PDH (Entscheidung 22.12.2026)

Der Anwender hat **noch keinen Telegram-Bot und kein Meta-Konto**. Die Einrichtung wird aus dem PDH heraus geführt: Verwaltung → Messenger → „Einrichten“ (Recht `messenger.setup`), je Anbieter ein Assistent mit Zustandsanzeige (offen / geprüft / aktiv / Fehler).

**Telegram:** (1) Anleitung mit Link zu `t.me/BotFather`: `/newbot`, Name wählen, Token kopieren; (2) Token eintragen (verschlüsselt, nie wieder angezeigt); (3) Prüfung `getMe` zeigt Botname; (4) „Testnachricht an mich“ (nach eigener Kopplung); (5) Schalter „aktiv“ startet das Polling. Status: Botname, letzte Abfrage, Fehler.

**WhatsApp:** (1) Anleitung mit Links: Meta-Business-Konto, Unternehmensprüfung, App „Business“ mit Produkt WhatsApp, Telefonnummer hinzufügen; (2) eintragen: Telefonnummer-ID, Business-Konto-ID, Zugriffstoken, App-Secret; (3) Prüfung per Abfrage der Nummer (Name, Qualität, Status) und des Tokens; (4) das PDH **erzeugt und zeigt** Webhook-Adresse und Verifizierungs-Token (zum Kopieren in die Meta-App) und die Anleitung für die Cloudflare-Regel nur für `/hooks/whatsapp`; (5) Vorlagen: Standardtexte je Sprache, Status von Meta; (6) Testnachricht; (7) aktiv.

**Grenze, ehrlich:** Das PDH kann **nicht** selbst: den Bot bei Telegram anlegen (BotFather ist ein manueller Chat), das Meta-Business-Konto eröffnen, die Unternehmensprüfung bestehen, die Telefonnummer bei Meta bestätigen, die Meta-App anlegen, den Webhook in der Meta-App eintragen oder die Cloudflare-Regel setzen. Es **führt nur** durch die Schritte, prüft, was prüfbar ist, und zeigt Fehler im Klartext.
**Automatisierbar (zu prüfen gegen die Meta-Dokumentation):** Vorlagen per API bei Meta **einreichen** und deren Freigabestatus abfragen (Message-Templates-Schnittstelle des Business-Kontos); die Freigabe selbst entscheidet Meta. Bei Ablehnung zeigt das PDH den Grund und erlaubt Anpassen und erneutes Einreichen.

## 6. Benachrichtigungs-Einstellungen und Inhalt

**Einstellung je Person und Ereignisart** (im PDH bisher: Schalter `mail_notifications` je Benutzer und Push-Gruppen global – es gibt noch keine Matrix): Neue Seite „Meine Kanäle“ mit Tabelle **Ereignisart × Kanal**.
Ereignisarten der ersten Fassung: *mir zugewiesen*, *neue Störung in meinem Bereich (nur wer heute Alarm-Empfänger ist)*, *Frist/Wartung fällig*, *Antwort auf meine Meldung*, *Systemhinweise (nur Administrator)*.
**Vorgabe: aus**, nichts geht ohne ausdrückliches Einschalten durch die Person an einen Messenger (auch nicht nach der Kopplung). Zuweisung als einzige Voreinstellung „an“ nach Kopplung vorschlagen – **Frage 5**.

**Inhalt der Nachrichten:** Kurzhinweis mit Link, z. B. „PDH: Neue Störung Nr. 1234 – bitte öffnen: https://…/faults/<id>“.
- **Nie** in der Nachricht: Beschreibungen, Kommentare, Namen von Personen, Maschinen-/Kundendaten, Lösungstexte, Dokumentinhalte, Zahlen aus Messwerten, Kennwörter/Einmallinks zur Anmeldung. Link führt zur normalen Anmeldung (Rechte gelten dort).
- Erlaubt: Art des Vorgangs, Nummer, Dringlichkeit als Wort, Anlage-Kurzname **nur wenn** „Anlagennamen zeigen“ vom Administrator eingeschaltet ist (Vorgabe aus – Maschinenname kann ein Betriebsgeheimnis sein).
- Sprache nach Sprache der Person (de/en/ro/tr/mk, Rückfall de); Texte als Vorlagen in der Übersetzungsablage, WhatsApp-Vorlagen je Sprache bei Meta freigegeben.
- Länge höchstens 300 Zeichen, keine Formatierung außer dem Link (Telegram: `link_preview` aus, damit Telegram den Link nicht abruft und keine Vorschau mit Inhalt entsteht).
- Antworten des Bots (Stufe 2) folgen derselben Regel: `/status` zeigt Nummer, Art, Status – **keine** Titel. **Annahme:** Titel sind in Betrieben oft unkritisch, aber nicht immer; Schalter „Titel in Antworten“ pro Betrieb (Vorgabe aus), Frage 4.

## 7. Rechte und Sicherheit

**Rechte** (neuer Bereich „Messenger“ unter Verwaltung; **Annahme:** kein eigener Eintrag in der Seitenleiste, daher kein neues `bereich.*`-Recht – wäre sonst nach `area_rights.go` per Migration nachzuziehen). Alle per Migration anlegen und den Rollen geben, die es bisher stillschweigend durften (hier: niemand außer admin), einordnen in `hierarchy.go`:

| Recht | Wirkung | Einordnung |
|---|---|---|
| `messenger.use` | eigene Kanäle koppeln/lösen, Einstellungen „Meine Kanäle“ | Leserecht des Bereichs; **Vorgabe an alle Rollen** (sonst können Zeitarbeitskräfte nicht koppeln) |
| `messenger.report` | per Chat melden/antworten (Stufe 2) | schließt `messenger.use` ein; Prüfung zusätzlich über das Recht, das die Meldung selbst verlangt (z. B. Störung anlegen), mit `hasPermRec` an der Anlage |
| `messenger.setup` | Kanäle einrichten, Token/Vorlagen/Monatsgrenze, Kanal ein-/ausschalten | **ohne** Abteilungsebene (wirkt betriebsweit), schließt `messenger.view` ein |
| `messenger.view` | Kopplungen, Protokoll, Zähler sehen | Leserecht (Abteilung der Person zählt) |
| `messenger.block` | Kopplungen sperren/freigeben | schließt `messenger.view` ein; Abteilungsebene über `hasPermRec` auf die Person |
| `messenger.admin` | Bereichsadministrator: alles, endgültig löschen (Kopplungen, Protokoll) | `h.isAreaAdmin`, Löschrouten in `gateRules` |

- **Wer darf Nachrichten senden lassen?** Kein Mensch „schickt“ frei: Sendung entsteht nur aus Ereignissen mit Einstellung der Empfängerin. Ein Testversand („Testnachricht an mich“) ist für `messenger.use` an die eigene Kopplung erlaubt, mit Zeitsperre (1/Minute).
- Schreibende Wege unter `/api/v1` bekommen Regeln in `gateRules` (`TestAPIV1WritesAreGuarded`); der Webhook ist **kein** `/api/v1`-Weg.
- Die Stufe-2-Aktion läuft **im Namen des gekoppelten Kontos** über denselben Code wie die Oberfläche (keine Sonderrechte); Abteilungsgrenze und Stammabteilung des Administrators (`admin_home_gate.go`: neuer Pfad `/hooks/…` kennt keine Datensatz-Adresse – die Prüfung steckt im aufgerufenen Fachcode, Test mit erlaubtem und fremdem Datensatz).
  Der Eingang setzt einen Akteur wie „Bearer/App/Karte: ohne Freigabe“ (`adminActorCtx`) – **zu prüfen** gemäß AGENTS.md („Jeder neue Weg, auf dem eine Person handelt“).

**Sicherheit:**
- Webhook: Signatur/Secret **vor** jeder Verarbeitung, Rumpfgrenze, Zeitgrenze, keine Fehlerdetails nach außen, gleiche Antwort für unbekannt/abgelaufen/falsch. Telegram im Polling: Antworten nur von dem Chat, der gekoppelt ist.
- **Keine Befehle ohne Kopplung**; nicht gekoppelte Absender bekommen höchstens eine Antwort pro Stunde (kein Reflexions-/Spam-Missbrauch). Gruppenchats werden ignoriert, Kanalbeiträge ebenso.
- **Einsatzende/Sperre:** Läufer prüft täglich und bei jeder Sendung `users.active` und `valid_until`; Konto gesperrt oder Einsatz vorbei → Kopplung `gesperrt`, Adresse gelöscht, laufende Outbox verworfen. Gleiches bei Rollenwechsel, der das Recht entzieht.
- **Einmal-Code:** zufällig aus dem System-Zufallsgenerator, nur Hash gespeichert, 10 Minuten, einmal, 5 Fehlversuche je Chat/Nummer und je Konto, danach Sperre 1 Stunde; neuer Code macht den alten ungültig. Ein bereits gekoppelter Chat kann nicht an ein zweites Konto gekoppelt werden (eindeutiger `address_hash`).
- **Keine Gesprächsdaten** außer Befehl und Verweis; Protokoll in `messenger_log` und im Änderungsverlauf der Person (wer koppelte/löste/sperrte, ohne Chat-ID im Klartext). Aufbewahrung: Frage 7.
- Spam-Grenzen: je Person höchstens 30 Nachrichten/Stunde und 100/Tag über alle Messenger; Sammelzusammenfassung („5 neue Meldungen: Link“) statt Einzelnachrichten, wenn überschritten; Monatsgrenze für WhatsApp-Vorlagen.
- Geheimnisse nur über die Einstellungsablage (v2), nie in Protokoll, Fehlermeldung oder Sicherung im Klartext. Fehlertexte für die Anzeige über `database.UserError`.
- Wirkung nach außen und Auftragsverarbeitung: AV-Verträge mit Telegram (hat keinen klassischen AV-Vertrag, Drittland) und Meta; **Hinweis an den Anwender**, Datenschutzbeauftragten einzubinden (Frage 7).

## 8. Oberfläche

- **Verwaltung → Messenger (Einstellungen)** für `messenger.setup`: je Anbieter eine Karte: Schalter, Token/Schlüssel (nur setzen), „Verbindung prüfen“ (Telegram `getMe`, WhatsApp Nummer/Qualität), Webhook-Adresse zum Kopieren, Vorlagenliste mit Status (WhatsApp), Monatsgrenze, Schalter „Anlagennamen/Titel zeigen“, Zähler (gesendet, fehlgeschlagen, aufgegeben, gekoppelt).
- **Kopplungen (Liste)** für `messenger.view`/`messenger.block`: Person, Kanal, Zustand, letzte Aktivität, „Sperren“/„Freigeben“; Filter nach Abteilung. Dazu der Reiter „Messenger“ an der Personenseite (`/users/{id}`).
- **Meine Kanäle** (Benutzermenü → „Meine Kanäle“, auch für Zeitarbeitskräfte): pro Anbieter „Koppeln“ (Code + Link + QR), Zustand, „Lösen“, Matrix Ereignisart × Kanal, „Testnachricht“. Beschriftung klar: „Wir senden nur Kurzhinweise. Was darin steht: …“.
- **Rahmen:** Menüband statt Kopfleisten-Knopf (AGENTS.md „Kopfleiste“): Eintrag in `ribbon.go` unter Verwaltung/Einstellungen und im Benutzermenü, Seitenaktionen in `page_actions.go`; beide Rahmen, **Fiori und Fluent, hell/dunkel**, 320–1366 px, Farben nur über Variablen, Texte über `pdhT`. Seite braucht Eintrag in `pageTemplateDefs`.
- **Handbuch:** neues Kapitel „Messenger (Telegram/WhatsApp)“ in `help.gohtml`, `helpChapterIDs`, Skizze in `help_figures.gohtml`; Schritte „Bot anlegen“, „Koppeln“, „Meta-Konto und Vorlagen“, „Tunnelpfad freigeben“; Kapitel „Administration“ (Rechte) und CHANGELOG (`### Neu`, `### Sicherheit`) mitpflegen.
- **Buchbares im Stamm** (Regel in AGENTS.md): trifft nicht zu – es entstehen keine Buchungen.

## 9. Pakete und Reihenfolge

Aufwand grob in Arbeitstagen **mit Prüfung, Test und Handbuch**, ohne Abnahme an echten Konten. Versionen vorläufig (0.82.335–337 sind belegt; 0.90.0 vergibt nur der Anwender; Nummern vor dem Merge gegen `origin/main` prüfen).

| Paket | Inhalt | Version | Tage |
|---|---|---|---|
| M0 Grundlage | Kanal-Schnittstelle, Tabellen, Outbox-Läufer, Einmal-Code, Rechte, „Meine Kanäle“ (ohne Anbieter, Fälschung im Test) | 0.82.338 | 3 |
| M1 Telegram Stufe 1 | Bot-Anbindung, Polling, Kopplung `/start`, Benachrichtigungen für 4 Ereignisarten, Einstellungsseite | 0.82.339 | 3 |
| M2 Telegram Stufe 2 | `/melden`, `/status`, Antwort = Kommentar, Duplikatschutz, Ratenbegrenzung | 0.82.340 | 3 |
| M3 WhatsApp Stufe 1 | Cloud API, öffentlicher Webhook-Pfad mit Signatur, Vorlagenverwaltung, Kopplung per Nachricht, Monatsgrenze | 0.82.341 | 4 |
| M4 WhatsApp Stufe 2 | Befehle und Antworten über das Fenster, Rückgriff auf gemeinsamen Befehlscode | 0.82.342 | 2 |
| M5 Verwaltung/Protokoll | Kopplungsliste, Sperren, Protokoll, Aufbewahrung/Löschlauf, Zähler | 0.82.343 | 2 |

Zusammen etwa 17 Tage; Telegram (M0–M2) nutzbar nach etwa 9 Tagen. M5 kann teilweise schon in M1 (Sperren/Lösen) vorgezogen werden, falls Datenschutz es vor dem ersten Einsatz verlangt.
Jedes Paket: eigene Version und Eintrag, Prüfung nach dem Ablauf in AGENTS.md „Prüfung vor jedem Merge“, Codex-Prüfung (ohne Zugangsdaten).

## 10. Tests und Abnahmen

**Automatisch (ohne echte Konten):** Anbieter-Fälschung mit allen Ereignissen; Signaturprüfung (richtig, falsch, fehlend, manipulierter Rumpf, zu groß); Einmal-Code (Ablauf, Wiederverwendung, Fehlversuch-Bremse, zweites Konto); Duplikat bei Telegram `update_id`/Meta `message.id`;
Outbox (Wiederholung, Aufgeben, Doppelversand durch zwei Läufer, `dedupe_key`); Einsatzende/Sperre entzieht Kopplung und Adresse; Abteilungsgrenze beim Melden/Antworten (erlaubter und fremder Datensatz); Rechte-Hierarchie (`TestPermHierarchyCoversAllPermissions`);
Nachrichteninhalt enthält nie Titel/Beschreibung (Wächter auf die Vorlagen); Geheimnisse nie in Antwort/Protokoll; Webhook-Pfad ist der einzige neue anmeldefreie Pfad; Integrationstest mit frischer Postgres für Migrationen (zweimal hintereinander).

**Nur mit echten Konten (als „Abnahme an echten Systemen“ führen, kein Blocker für 0.90.0):**
- Telegram: echter Bot (BotFather), echtes Handy; Kopplung, Hinweis, `/melden`, Antwort, Sperre, Lösen, Rollentausch im Verbund (kein doppeltes Polling).
- WhatsApp: Meta-Business-Konto, verifizierte Nummer, freigegebene Vorlagen je Sprache, öffentlicher Tunnelpfad, Signaturprüfung mit echtem App-Secret, Kosten-Zähler gegen Meta-Abrechnung.
- Browser: „Meine Kanäle“ und Einstellungen in Fiori/Fluent, hell/dunkel, 320–1366 px.

## 11. Entscheidungen für den Anwender

1. **Telegram: Polling oder Webhook?** **BEANTWORTET (22.12.2026): Polling** (sicherer, kein öffentlicher Eingang).
2. **Ein Bot je Betrieb oder je Abteilung?** *Empfehlung:* ein Bot je Betrieb (ein Token, eine Kopplung je Person); Abteilungen unterscheiden sich über Rechte, nicht über Bots.
3. **WhatsApp: Gibt es ein Meta-Business-Konto und eine freie Nummer, und sind die Kosten je Nachricht in Ordnung?** *Stand 22.12.2026: noch kein Konto (und kein Telegram-Bot) – Einrichtung über den Assistenten im PDH (Abschnitt 5a). Offen bleibt die Kostenfreigabe.* *Empfehlung:* erst Telegram fertigstellen und WhatsApp nur bauen, wenn Konto und Nummer vorhanden sind; Monatsgrenze einführen.
4. **Dürfen Titel/Anlagennamen in Nachrichten stehen?** *Empfehlung:* nein (nur Art, Nummer, Link); Schalter je Betrieb, Vorgabe aus.
5. **Vorgabe nach der Kopplung:** nur „mir zugewiesen“ an, alles andere aus? *Empfehlung:* ja, so braucht niemand etwas einzustellen und es gibt keine Überraschung.
6. **Zeitarbeitskräfte (nur Karte, ohne E-Mail):** Dürfen sie selbst koppeln, und sollen sie dafür überhaupt Stufe 2 (melden) bekommen? *Empfehlung:* ja zu Stufe 1 und `/melden` mit gleichen Rechten wie am Terminal; Kopplung endet automatisch mit dem Einsatzende. Hinweis: Zeitarbeitskräfte, die nur mit Karte anmelden, sehen „Meine Kanäle“ erst nach Anmeldung am Bildschirm – Alternative: Kopplung am Terminal per Karte (mehr Aufwand, **zu prüfen**).
7. **Aufbewahrung und Datenschutz:** Protokoll 90 Tage, Outbox/Inbox 30 Tage, Chat-IDs sofort bei Lösen löschen? Datenschutzbeauftragte/Betriebsrat einbinden? *Empfehlung:* diese Fristen; Einbindung vor dem ersten Einsatz mit echten Personen.
8. **Abteilungsgrenze beim Melden:** darf man per Chat nur an Anlagen der eigenen Abteilung (samt Unterabteilungen) melden, oder auch an fremden wie beim Anlagen-Scan („Gast-Meldung“)? *Empfehlung:* nur wie in der Oberfläche (gleiche Sicht und Rechte), keine Sonderregel.
9. **Sprachen der Nachrichten:** de/en/ro/tr/mk nach Sprache der Person, Rückfall de? *Empfehlung:* ja für Telegram sofort; für WhatsApp je Sprache eine Meta-Vorlage – anfangs de und en, weitere nach Bedarf.
10. **Öffentlicher Weg für WhatsApp:** darf ein einzelner Pfad (`/hooks/whatsapp`) im Cloudflare-Tunnel ohne Anmeldung öffentlich erreichbar sein (nur mit Signaturprüfung)? *Empfehlung:* ja, sonst ist WhatsApp nicht möglich; Telegram braucht das nicht.
