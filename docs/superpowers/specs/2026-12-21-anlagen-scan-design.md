# Anlagen-Scan: Kommentar oder neuer Vorgang (0.82.308–0.82.310)

Stand 21.12.2026. Neuer Entwurf, ersetzt nichts, wird aus AGENTS.md verlinkt. Wortlaut des Anwenders:
„Beim scannen eines Anlagen Codes soll bei vorhandenem Vorgang dieser oder dies angezeigt werden und nachfragen ob eine Kommentar zu einer Störung hinzugefügt werden soll oder ein neuer Vorgang gestartet wird. Wird ein neuer Vorgang gestartet so geht es wie im easy Mode weiter. Bei Kommentar wählt man den Vorgang und ein Kommentarfeld mit optionaler Benutzer Eingabe auf. Mit dem Button hinzufügen wird der Kommentar dem Vorgang angehängt. Mit dem Button Fertigmelden wird der fertig melde Assistent ausgeführt. Dort ist ein Sprung zur Anmeldung in pdh nötig damit nicht jeder fertig melden kann. Wird der Qr Code aus Pdh mit dem Code Scanner gescannt wir in dessen Namen agiert.“
Antworten: „2- mindestens 3 buchstaben wenn eingabe erfolgt, 4-nur instandhalter und anlagenverantwortliche mit dementsprechenden rechten, 5. beide, 6. abmelden zusätzlich nach zeit X nach fertig melden“ (übrige Fragen: wie empfohlen).

Grundlage: Bestandsaufnahme vom 21.12.2026 (easy_mode.go, scan.go, asset_info.go, feed_guest.go, work_feed_write.go, completion.go, global_dashboard_complete.go, Migration 272).

## A) Ohne Anmeldung (Handy-Kamera, `/e/{id}`) – Paket P1 (0.82.308)
- Gibt es an der Anlage (samt Unteranlagen) offene **Störungen oder Tickets** (keine Aufgaben/Wartungen für Gäste), erscheint zuerst eine Auswahl: Karten der offenen Vorgänge (Titel, Art, Status, „seit“, Unteranlage, keine Namen) und zwei Knöpfe **„Kommentar zu einer Meldung“** / **„Neue Meldung“**. Ohne offene Vorgänge bleibt es wie heute.
- **Neue Meldung:** unverändert der Easy-Ablauf.
- **Kommentar:** Vorgang wählen (bei genau einem schon gewählt), Kommentarfeld (übersetzt wie die Meldung), freiwilliges Feld Kürzel/Name – **wenn etwas eingegeben wird, mindestens 3 Buchstaben**. Knöpfe **Hinzufügen** und **Fertigmelden**.
- **Hinzufügen:** `POST /e/{asset}/comment`; Server prüft Teilbaum der Anlage, offen, nicht archiviert, nicht gesperrt, Art Störung/Ticket. Autor „Gast“, Kennzeichen „über QR-Code, ohne Anmeldung“, Herkunft `guest_link` wiederverwenden (geht nie an Fremdsysteme, Archiv-Schutz greift).
- Missbrauchsschutz wie `guestWriteGate`/Easy: Herkunftsprüfung, 10/min je Absender, 200/h gesamt, 20/h je Anlage, 10/h je Vorgang, Kopfzeile `X-PDH-Easy`, Honigtopf, höchstens 2000 Zeichen, Name höchstens 80, doppelter Text am Vorgang in 10 min verworfen, Wartungs-/Spiegelsperre. Firmenschalter „Easy-Mode: Kommentare ohne Anmeldung“ (Vorgabe an, ändern darf wer den Easy-Modus schaltet).

## B) Fertigmelden mit Anmeldesprung – Paket P2 (0.82.308/309)
- Knopf **Fertigmelden** merkt einen eingegebenen Text nur im `sessionStorage` und springt zu `/login?next=/a/{asset}?fertig={kind}:{id}`. Nach der Anmeldung öffnet die Seite den Fertigmelde-Assistenten (`pdhComplete`) für genau diesen Vorgang mit dem Kommentarentwurf.
- **Strengere Regel auf diesem Weg:** Fertigmelden darf nur, wer **Instandhalter oder Anlagenverantwortlicher** ist und das entsprechende Recht hat (Recht zum Beheben/Abschließen am Vorgang bzw. zuständig/verantwortlich für die Anlage); die Regel „Vorgang ohne Zuständige darf jede angemeldete Person“ gilt hier **nicht**. Ohne Recht: Hinweis, Infoseite bleibt. Prüfung über `hasPermRec` und Abteilungsregel.
- Nach dem Fertigmelden: Knopf **„Abmelden“** und **automatische Abmeldung nach X Minuten** (Einstellung, Vorgabe 2 Minuten), nur für Sitzungen, die über diesen Sprung begonnen wurden (andere Sitzungen laufen normal weiter).

## C) Angemeldet scannen (PDH-Widget „Scannen“, App) – Paket P3 (0.82.310)
- Gehandelt wird **über die Sitzung der Person**, nie über den Code (Etiketten bleiben neutral; kein Name im QR-Code). `ScanWeb` hängt `?scan=1` an, das nur die Anzeige steuert.
- Dieselbe Auswahl; **Kommentar** über die vorhandene Route `POST /work/{kind}/{id}/feed`; **Fertigmelden** öffnet direkt `pdhComplete` (gleiche strengere Prüfung wie B); **Neu** wahlweise normaler Neu-anlegen-Assistent mit vorbelegter Anlage **oder** Easy-Schritte im eigenen Namen (neue Route `POST /a/{id}/report` hinter der Anmeldung, Ersteller = Person, `hasPermRec`-Prüfung, Eintrag in `adminHomeRecordRe`) – beide sollen anbietbar sein.

## Rechte und Abteilung
- Gäste: keine Rechte; Schutz nur über Firmenschalter und Grenzen. Angemeldete: vorhandene Rechte, `hasPermRec`, Abteilungs- und Stammabteilungsregel; Routen `/a/`, `/work/`, `/complete/` in `adminHomeRecordRe` prüfen.
- Handbuch (Kapitel `qrcodes`, Abschnitt `easy-mode`, Skizze), CHANGELOG (### Neu/Sicherheit), Tests für Teilbaum, gesperrt, archiviert, geschlossen, Grenzen, Herkunft, kein Abgleich, 3-Buchstaben-Regel, Rechte des Fertigmeldens, Auto-Abmeldung.
