# Zwei-Faktor-Anmeldung – Entwurf

Stand 28.12.2026. Vom Anwender vorgegeben bzw. bestätigt; „gleich bauen“.

## Ziel

Verwaltungsrechte und Rechte über die eigene Abteilung hinaus sollen nicht allein am Passwort hängen.

## Vorgaben des Anwenders

- **Methode:** 6-stelliger Code aus Microsoft Authenticator (TOTP, RFC 6238; andere Apps gehen damit auch).
  Ohne Internet und ohne fremden Dienst. 10 Ersatzcodes, je einmal gültig.
- **Pflicht:** Mindestens **ein** Administrator muss 2FA haben. Alle anderen – auch weitere Administratoren –
  freiwillig, mit Hinweis.
- **Ohne 2FA wirken nur die Rechte in der eigenen Stammabteilung.**
- **Einführung:** beim Anmelden einrichten, niemand wird ausgesperrt.
- **Notfall:** ein anderer Administrator setzt zurück; gibt es nur einen, ein Befehl direkt am Server.
- **Wege ohne Passwortfeld:** Anmeldung mit Karte gibt keine Verwaltungsrechte. Bei SSO zählt, was der Anbieter prüft.
- **SSO:** Eine SSO-Anmeldung gilt **24 Stunden**, danach neu anmelden.
- **Installierte Web-App am Handy** (Nachtrag 28.12.): Die Anmeldung gilt, **solange sie benutzt wird**. Nach
  **24 Stunden ohne Benutzung** neu anmelden. Das geht den 24 Stunden bei SSO vor.
- Passkeys: später, nicht Teil.

## Wege

1. **TOTP im PDH (gewählt).** Läuft ohne Internet, wenig Bauaufwand.
2. Passkeys. Sicherer, mehr Aufwand, braucht HTTPS mit festem Namen. Später.
3. Nur über SSO. Kein Bau, lokale Anmeldung bliebe ungeschützt. Verworfen.

## Festlegungen für den Bau (Claude, Anwender kann ändern)

- **Schalter, ab Werk aus.** Verwaltung → „Zwei-Faktor-Anmeldung“. Die Einschränkung auf die Stammabteilung gilt erst,
  wenn eingeschaltet. Einschalten darf nur ein Administrator, der selbst 2FA eingerichtet hat und gerade damit
  angemeldet ist. So verliert niemand durch das Update Rechte. 2FA einrichten kann jeder auch bei ausgeschaltetem
  Schalter. Vor dem Einschalten zeigt die Seite, wie viele Konten ohne 2FA Rechte verlieren würden.
- Code bei **jeder** Anmeldung mit Passwort. Kein „Gerät merken“.
- Solange bei eingeschaltetem Schalter kein aktiver Administrator 2FA hat (z. B. nach Zurücksetzen), muss jeder
  Administrator sie beim Anmelden einrichten. Der letzte Administrator mit 2FA kann sie nicht selbst abschalten,
  nicht deaktiviert, gelöscht oder herabgestuft werden, solange der Schalter an ist.
- **„Nur Stammabteilung“:** Rechte „überall“ und Rechte anderer Abteilungen wirken nur in der Stammabteilung samt
  Unterabteilungen. Verwaltungsrechte ohne Abteilungsbezug (Benutzer, Rollen, Server, Sicherung …) wirken nicht.
  Wer keine Stammabteilung hat, behält nur, was ohne Abteilung für jeden gilt (eigene Sachen, eigene Buchungen).
  Dafür die vorhandene Abteilungsgrenze nutzen (`admin_home_gate.go`, `rbac/scope.go`), keine zweite Regel.
- Ob eine **Sitzung** als „mit zweitem Faktor“ gilt, entscheidet der Anmeldeweg: Passwort + Code oder Ersatzcode:
  ja. SSO: ja (24 h). Karte: nein. Passwort ohne 2FA: nein.
- **Zugänge ohne eigene Anmeldung** (App-Geräte, KI-/MCP-Zugang, Terminals, Push): Ein solcher Zugang gilt als „mit
  zweitem Faktor“, wenn er aus einer solchen Sitzung heraus gekoppelt wurde. Ein Passwort allein (API-Anmeldung,
  Basic) reicht bei Konten mit 2FA nie.
- Das Geheimnis wird verschlüsselt gespeichert, Ersatzcodes nur als Prüfsumme. Ein Code gilt nur einmal.
  Fehlversuche bremsen wie bei der Anmeldung.
- Einrichten: QR-Code und Text zum Abtippen, Bestätigung mit einem Code, danach die Ersatzcodes einmal zeigen.
  QR-Code auf dem Server bzw. mit mitgelieferter Bibliothek erzeugen, nie über einen fremden Dienst.
- Zurücksetzen durch einen anderen Administrator (Benutzerverwaltung, Recht Benutzer verwalten, überall); Befehl am
  Server für den letzten. Beides im Protokoll. Zurücksetzen beendet die Sitzungen der Person.
- Hinweis für alle ohne 2FA nach der Anmeldung: was fehlt und wie man es einrichtet.
- Neue Oberfläche nur im neuen Rahmen, die Anmeldeseite in Fiori und Fluent, hell und dunkel; Widget für
  Administratoren („Konten ohne 2FA“); Handbuch, Änderungsprotokoll (`### Sicherheit`), Übersetzungen.
