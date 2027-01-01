# Anmeldung per QR-Code statt 2FA-Code – Entwurf

Stand: 01.01.2027 · Status: vom Anwender am 01.01.2027 bestätigt

## 1. Absicht

Wer die App am Handy hat, soll beim Anmelden am Rechner keinen 6-stelligen Code abtippen müssen: Der
Rechner zeigt einen QR-Code, das Handy scannt ihn, die Person bestätigt, der Rechner macht weiter.
Der QR-Code ersetzt **nur den zweiten Faktor** – Benutzername und Passwort bleiben.

## 2. Wege und Entscheidung

| Weg | Dafür | Dagegen |
| --- | --- | --- |
| Eigener PDH-QR-Code | steht über dem Codefeld, ohne Bluetooth, zeigt am Handy den anfragenden Rechner | Bau in Server, Webseite und App |
| Passkey „mit anderem Gerät“ | im Browser schon eingebaut, schützt auch gegen untergeschobene Codes | QR im Browserfenster, braucht https und Bluetooth |

**Entschieden (Anwender 01.01.2027):** beide, wahlweise, mit Umschalten, wenn eine Anmeldung nicht klappt.
Der eigene QR-Code geht auch über Mobilfunk, abgesichert durch einen Zahlenabgleich.

## 3. Was man sieht

Auf der 2FA-Seite am Rechner, von oben nach unten:

1. QR-Code mit dem Satz „Mit der PDH-App scannen“ und einer **zweistelligen Zahl** – nur bei Personen mit
   verknüpftem Handy.
2. Das Codefeld wie bisher (bleibt immer nutzbar).
3. Der vorhandene Passkey-Knopf.

Klappt der QR-Weg nicht (abgelaufen, abgelehnt, falsche Zahl), nennt die Seite den Grund und bietet
„Neuen QR-Code“, Passkey und Code an. Scheitert der Passkey, verweist sie auf QR-Code und Code.

Am Handy: „Anmeldung bestätigen“ mit Benutzername, Browser und Betriebssystem des Rechners, IP-Adresse,
Uhrzeit und dem Hinweis „gleiches Netz“ oder deutlich „**anderes Netz** – nur bestätigen, wenn du selbst
gerade an diesem Rechner sitzt“. Dann die Zahl vom Rechner eintippen und mit Fingerabdruck, Gesicht oder
Geräte-PIN bestätigen. Daneben „Ablehnen“.

## 4. Wer „mit App“ ist

- **PDH-App (Android):** ein freigegebenes persönliches Gerät, das mit zweitem Faktor gekoppelt ist.
  Team-Geräte zählen nicht (mehrere Personen).
- **Installierte Webseite (auch iPhone):** In der installierten Webseite einmal „Mit diesem Handy am PC
  anmelden“ einschalten. Dafür braucht es einen Passkey auf dem Handy. Gescannt wird **in** der Seite
  (beim iPhone hat die installierte Seite eine eigene Anmeldung, die Systemkamera landet in Safari).

Wer nichts davon hat, sieht die 2FA-Seite wie bisher.

## 5. Sicherheit

- Der QR-Code trägt nur eine Zufallskennung (`pdh-login:…`), keine Adresse und keine Anmeldedaten. In der
  Datenbank steht nur ihre Prüfsumme.
- Gültig 2 Minuten, einmal verwendbar, eine je halber Anmeldung und an genau den Browser gebunden, der das
  Passwort eingegeben hat.
- Bestätigen kann nur **dieselbe Person**, die sich am Rechner anmeldet.
- Falsche Zahl: Die Anfrage ist verbraucht. Fehlversuche laufen über die vorhandene Bremse für zweite Faktoren.
- Handy-Nachweis: Installierte Webseite mit Passkey (der Server prüft die Bestätigung). PDH-App mit dem
  Geräteschlüssel; den Fingerabdruck verlangt die App, der Server kann ihn nicht nachprüfen.
- Zählt als Anmeldung mit zweitem Faktor. Konto, Sperre und Sitzungsstand werden beim Abschluss neu geprüft.
- Protokoll: wer, welches Handy, welcher Rechner, bestätigt oder abgelehnt.
- **Restrisiko:** Wer das Passwort schon kennt, kann eine Person dazu überreden, seinen QR-Code samt Zahl zu
  bestätigen. Dagegen helfen nur die Angaben zum Rechner, die Netzwarnung und Aufmerksamkeit. Der Passkey-Weg
  hat dieses Risiko nicht.

## 6. Nicht dabei

Anmelden ohne Passwort, Anmeldung am Terminal, am Spiegelserver und beim erstmaligen Einrichten des zweiten
Faktors.

## 7. Bau

1. **Server, Anmeldeseite, installierte Webseite** (damit läuft es schon auf iPhone und Android).
2. **PDH-App für Android** (Repository pdh-app): Scannen, Bestätigen, Fingerabdruck.

Migration für die Anfragen und das verknüpfte Handy; Handbuch, Änderungsprotokoll, Tests.

## 8. Meine Festlegungen (bitte ansehen)

- Schalter „Anmeldung per QR-Code“ unter Zwei-Faktor, **ab Werk aus**.
- Die Zahl wird eingetippt, nicht aus drei Vorschlägen gewählt (Raten geht schlechter).
- Verknüpfte Handys stehen auf der Seite „Zwei-Faktor-Anmeldung“ und lassen sich dort entfernen; Zurücksetzen
  und Ersatzcode nehmen sie mit, wie die Passkeys.
- Kein eigenes Widget: Auf der Startseite gibt es dazu nichts zu zeigen.
