# E-Mail-Eingang: Tickets und Störungen per Mail (Entwurf)

Stand 22.12.2026, Entwurf zur Bestätigung. Auftrag des Anwenders: „Kann dann auch per Mail ein Ticket erstellt werden?“ Antworten: (1) Microsoft-Postfach, (2) unbekannte Absender in eine Prüfliste, (3) die Mails gehen an die im Benutzerstamm hinterlegten **Broker**, dazu „evtl. noch einen Mail-Broker-Haken“.

## 1. Ziel

Eine Mail an ein Postfach des Betriebs (z. B. `instandhaltung@…`) wird im PDH zu einem Ticket oder einer Störung – oder landet zuerst in einer Prüfliste. Antworten auf die Eingangsbestätigung werden Kommentare am richtigen Vorgang.

## 2. Bestand im PDH (zu prüfen beim Bau)

| Baustein | Stand | Fundstelle |
|---|---|---|
| Microsoft-Anbindung (Graph, Anmeldung, Mailversand) | vorhanden | `internal/web/mail_graph.go`, `microsoft_account.go` |
| Broker im Benutzerstamm (Haken Tickets, Störungen, Aufgaben, Wartungen) | vorhanden, Migration 070 | `broker.go`, `user_team.go`, `assignment_new.go`, `work_board.go` |
| Eingangsbestätigung (Kommentar bei neu angelegtem Vorgang aus dem Abgleich) | 0.82.340 | `internal/modules/extsync/ack_reply.go` |
| Virenprüfung | ClamAV auf `pipi` (Zusatzdienst) | Zusatzdienste |
| Geschützter Ausgangs-Client | vorhanden | `outbound_guard.go` |

## 3. Ablauf

1. **Abholen:** Das PDH fragt das Postfach in festem Takt ab (Voreinstellung 2 Minuten, 1–30). Nur ausgehende Verbindungen zu Microsoft Graph, kein öffentlicher Eingang. Gelesene Mails werden in einen Ordner „PDH verarbeitet“ verschoben (nicht gelöscht).
2. **Absender prüfen:** Ist die Adresse einer Person im PDH zugeordnet (Benutzer, Ansprechpartner), gilt sie als **bekannt**. Sonst ist sie **unbekannt**.
3. **Bekannt:** Ticket (oder Störung) entsteht sofort. Betreff = Titel, Text = Beschreibung, Anhänge werden Dokumente, Ersteller = die Person. Die Art steht in der Postfach-Einstellung (Voreinstellung Ticket; das Wort „Störung“ im Betreff kann auf Störung umstellen – abschaltbar).
4. **Unbekannt:** Die Mail kommt in die **Prüfliste**. Dort sieht man Absender, Betreff, Text und Anhänge (Anhänge erst nach Virenprüfung) und wählt: *als Ticket anlegen*, *als Störung anlegen*, *verwerfen*, *Absender sperren*. Es entsteht nichts von selbst.
5. **Zuweisung:** Neue Vorgänge aus einer Mail sind **nicht zugewiesen** und gehen damit an die **Broker** (Haken „Broker für Tickets“ bzw. „… für Störungen“ im Benutzerstamm, wie im Leitstand). Anlage/Abteilung: feste Vorgabe je Postfach, sonst setzt der Broker sie beim Zuweisen.
6. **Antwort-Mails:** Die Eingangsbestätigung enthält einen Bezugscode im Betreff (`[PDH-T-…]`). Antwort mit Code = Kommentar am Vorgang (Absender bekannt) oder Prüfliste (unbekannt). Ohne Code wird sie wie eine neue Mail behandelt.

## 4. Neu im Benutzerstamm: Mail-Broker

Neuer Haken **„Broker für E-Mail-Eingang“** (`broker_mail`, neben den vier vorhandenen). Wer ihn hat,
- sieht die Prüfliste und darf dort entscheiden,
- bekommt eine Benachrichtigung bei neuen Mails in der Prüfliste (je Person einstellbar).

Ist kein Mail-Broker gesetzt, gelten ersatzweise die Broker für Tickets/Störungen; sind auch diese leer, sehen Administratoren die Prüfliste. Der Haken folgt der Abteilungsebene wie die übrigen Broker-Haken.

## 5. Sicherheit und Datenschutz

- **Rechte:** neues Recht `mailin.review` (Prüfliste bearbeiten), `mailin.admin` (Postfach einrichten, Bereichsadministrator; endgültig löschen), jeweils über `hasPermRec`; Schreibwege in `gateRules`; Einordnung in `hierarchy.go`; Anzeigerecht nach Bereichsregel.
- **Fälschung:** Der Absender einer Mail ist fälschbar. Deshalb legt eine Mail eines „bekannten“ Absenders nur dann sofort an, wenn Microsoft SPF/DKIM/DMARC als bestanden meldet (Kopfzeile *Authentication-Results*); sonst Prüfliste. Voreinstellung: streng.
- **Anhänge:** Virenprüfung vor Sicht, Größe und Typen begrenzt (Voreinstellung 10 MB je Anhang, 25 MB je Mail, keine ausführbaren Dateien); eingebettete Bilder aus Signaturen werden ausgeblendet.
- **Text:** nur als Text gespeichert, HTML wird bereinigt, Links werden nicht geöffnet.
- **Schleifen:** Automatische Antworten (Auto-Reply, `Auto-Submitted`, Postfach-eigene Adressen) werden verworfen; je Absender höchstens N Mails pro Stunde (Voreinstellung 20), Duplikate über die Nachrichten-ID.
- **Zugang:** Der Zugriff auf das Postfach geht über das vorhandene Microsoft-Konto des PDH, in Exchange auf genau dieses Postfach beschränkt (Anwendungsrichtlinie). Token liegen verschlüsselt wie die übrigen Geheimnisse.
- **Datenschutz:** Mails enthalten personenbezogene Daten. Aufbewahrung der Prüfliste 30 Tage (verworfene Mails werden danach gelöscht); Protokoll ohne Mailtext. Datenschutzbeauftragte vor dem Einsatz einbinden.

## 6. Oberfläche

- Einstellungen: Verwaltung → Postfächer (Konto wählen, Postfach, Takt, Art, Voreinstellung Anlage/Abteilung, Strenge, Größen). Assistent mit Prüfung „Postfach lesbar“ und „Testmail“.
- Prüfliste als Seite mit Liste und Detail (Baum/Detail-Muster), Menüband-Aktionen; Kachel „Mails zu prüfen“ für Mail-Broker.
- Beide Rahmen, Fiori/Fluent hell/dunkel, Handbuch-Kapitel und Änderungsprotokoll.

## 7. Pakete

| Paket | Inhalt | Tage |
|---|---|---|
| E0 | Tabellen, Rechte, Haken „Mail-Broker“, Prüfliste (ohne Abholung; Test mit Attrappe), Regeln und Fälschungsschutz | 3 |
| E1 | Graph-Abholung, Takt, Anhänge mit Virenprüfung, Ticket/Störung anlegen, Eingangsbestätigung mit Bezugscode | 3 |
| E2 | Antwort-Mails als Kommentar, Schlüsselwort-Art, Absender sperren, Aufbewahrung/Löschlauf, Einstellungsseite | 2 |

Zusammen etwa 8 Tage ohne Abnahme am echten Postfach.

## 8. Offene Fragen an den Anwender

1. **Mail-Broker:** Neuer eigener Haken „Broker für E-Mail-Eingang“ (Empfehlung) – oder genügen die vorhandenen Broker für Tickets/Störungen?
2. **Art:** Voreinstellung Ticket; soll das Wort „Störung“ im Betreff eine Störung anlegen? (Empfehlung: ja, je Postfach abschaltbar.)
3. **Bekannte Absender:** sofort anlegen (nur bei bestandener Absenderprüfung, Empfehlung) – oder immer erst Prüfliste?
4. **Postfach:** Ein gemeinsames Postfach oder je Abteilung eines? (Empfehlung: zunächst eins, der Bau erlaubt mehrere.)
5. **Rechte in Exchange:** Wer richtet die Zugriffsbeschränkung des PDH auf das eine Postfach ein? (Ohne Beschränkung hätte die Anwendung Zugriff auf alle Postfächer.)
