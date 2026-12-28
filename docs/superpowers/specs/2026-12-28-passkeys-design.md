# Passkeys (Face ID, Fingerabdruck, Windows Hello) – Entwurf

Stand 28.12.2026. Umfang vom Anwender bestätigt. Baut auf `2026-12-28-zwei-faktor-design.md` auf.

## Bestätigter Umfang

- Passkeys mit Face ID auf iOS, Fingerabdruck und Windows Hello; Sicherheitsschlüssel sind nicht ausgeschlossen.
- Einrichten nach Anmeldung mit Code auf `/zwei-faktor`: benennen, auflisten (angelegt, zuletzt benutzt), entfernen;
  mehrere je Person.
- Zählt wie der Code: dieselben Merkmale der Sitzung.
- Ist die Anmeldung fällig, fragt die installierte Website direkt den Passkey ab; sonst Vorschlag im Namensfeld
  und ein Knopf. Fristen unverändert.
- TOTP bleibt der Grundweg und Voraussetzung. Ersatzcodes und Zurücksetzen entfernen auch Passkeys. „Mindestens ein
  Administrator“ zählt weiter über TOTP.

## Festlegungen (Claude, Anwender kann ändern)

| Frage | Festlegung | Grund |
|---|---|---|
| Passkey allein oder mit Kennwort? | Allein genügt; auch im zweiten Schritt nach dem Kennwort statt des Codes | Das Gerät prüft die Person (`userVerification: required`): Besitz und Merkmal, also zwei Faktoren |
| Nachweis beim Einrichten | Kennwort (oder eben erst SSO) **und** Code, wie bei „Neue Ersatzcodes“ | Eine liegen gelassene Sitzung legt keinen Zugang an |
| Nachweis beim Entfernen | Kennwort **oder** Code | nimmt nur Zugang weg; muss auch ohne Telefon gehen |
| Entfernen | beendet alle anderen Anmeldungen der Person | Hauptfall ist ein verlorenes Gerät |
| „Ersatzcodes entfernen Passkeys“ | Wer einen Ersatzcode **benutzt**, verliert alle Passkeys, mit Nachricht, und alle anderen Anmeldungen enden. Beim Einrichten eines Passkeys gilt er nicht. Neue Ersatzcodes erzeugen entfernt nichts | Ersatzcode heißt: Telefon fehlt. **Auslegung, bitte bestätigen** |
| Höchstzahl | 10 je Person | Übersicht |
| „Nur SSO“ | Passkey gilt nur für die Ausnahmen, wie das Kennwort | sonst wäre die Regel umgangen |
| Pflichtwechsel des Kennworts | wie nach dem Code | gleichwertig |
| Adressen | nur `https`-Namen aus „Öffentliche Adresse“ und den weiteren Adressen (`ssoBases`), dazu `localhost`. Der Host-Kopf wählt nur aus dieser Liste | nie blind aus der Anfrage |
| Andere Adressen | Knopf fehlt, kurzer Satz auf der Anmeldeseite (nur wenn es Passkeys gibt), Adressen auf `/zwei-faktor` | die Anmeldeseite nennt Fremden keine Adressen |
| Anmeldeseite | unverändert, solange niemand unter dieser Adresse einen Passkey hat | nichts ändert sich für andere |
| Herausforderung | unterschrieben, 5 Minuten, gebunden an ein Cookie des Browsers bzw. an Sitzung und Person. Beim Einlösen kommt ihre Prüfsumme in die Datenbank – ein zweites Mal gilt sie nicht | ohne Datenbankeintrag je Aufruf der Anmeldeseite; gilt auf beiden Servern |
| Zähler | Apple und synchronisierte Passkeys liefern 0: kein Vergleich. Läuft ein Zähler nicht vorwärts: Anmeldung abgewiesen, Protokoll, Nachricht | Hinweis auf eine Kopie |
| Bremse | je Absender wie beim Code; nicht je Konto | Unterschriften lassen sich nicht raten; sonst könnte man Fremde aussperren |
| Spiegel | Anmelden geht (Administratoren, nur unter passender Adresse); benutzte Herausforderungen im Speicher; Einrichten und Entfernen nur am aktiven Server | wie TOTP, auch dieselbe Grenze: am Spiegel Benutztes gilt am aktiven Server innerhalb der 5 Minuten noch einmal |
| Abmelden | danach keine Abfrage von selbst | sonst käme man nicht zur Seite |
| Anmeldung fällig in der installierten Website | auf Geräten, die schon einen Passkey benutzt haben (Cookie `pdh_pk`), öffnet statt des Leitstands die Anmeldeseite und fragt sofort | ohne Sitzung zeigt das PDH sonst den Leitstand, die Abfrage käme nie; Browser, andere Geräte und Hintergrundabfragen bleiben beim Leitstand |
| Rechte, Widget | keine neuen; „Konten ohne 2FA“ genügt | eigene Sache der Person |
| Nicht dabei | Terminal, Karte, Kiosk, Bildschirmschoner, Schnellanmeldung, Wartungsseite, Freigaben im KI-Zugang | nicht bestätigt |

Keine Antwort verrät, ob es ein Konto gibt: Die Anmeldung fragt ohne Namen, und jeder Fehlschlag hat denselben Text.

## Bibliothek

`github.com/go-webauthn/webauthn` v0.18.2 (BSD-3-Clause). Neu dazu: `go-webauthn/x`, `google/go-tpm`, `tinylib/msgp`,
`philhofer/fwd`. Eigene Bescheinigungen der Geräte (Attestation) werden nicht verlangt.
