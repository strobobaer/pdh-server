# SSH im Verbund (Kurzentwurf, 28.12.2026)

Zur Bestätigung durch den Anwender, noch nichts gebaut. Stand: `main` 0.82.482, am Code gelesen, nicht an
einem Verbund ausprobiert. Führt „Paket 2 Verbund“ aus `2026-12-16-ssh-cloudflare-design.md` aus und
**berichtigt dessen Abschnitt 5** (siehe unten).

## 1. Was SSH im PDH heute kann

| Funktion | Einzelserver | Verbund (zwei Server) |
|---|---|---|
| **SSH über Cloudflare:** befristet, nur hinter Cloudflare Access (`ssh_cloudflare*.go`) | ja | **gesperrt**; ein offener Zugang wird geschlossen |
| **SSH-Schlüssel** erzeugen oder übernehmen (`ssh_key.go`, `cmd/update-agent/ssh_key_api.go`) | ja | nur für den Server, an dem er eingetragen wird |
| **Terminal im Browser** (`host_terminal.go`; kein SSH, läuft über den Update-Agenten) | ja | nur am aktiven Server |
| **Dateien per SFTP** an andere Systeme (`internal/modules/energie/target.go`) | ja | ja |

SSH vom PDH zu anderen Geräten (Switch, Steuerung, fremde Server) gibt es außer SFTP nicht. Die beiden
Server selbst sprechen über einen eigenen Kanal miteinander, nicht über SSH (`cmd/pdh-ha/mirror_channel.go`).

**Berichtigung:** Der Entwurf vom 16.12. nahm an, Cloudflare verteile Verbindungen auf beide Server. Im
gespiegelten Verbund startet `pdh-ha` den Tunnel aber **nur am aktiven Server** (`cmd/pdh-ha/svc.go`,
`tunnel_setup.go`). Ein Name führt also immer zum aktiven Server; ein zweiter Tunnel ist dafür nicht nötig.

## 2. Was nach einem Rollentausch fehlt

1. **Schlüssel:** `authorized_keys` wird nicht gespiegelt (`internal/ha/mirror.go`). Am neuen aktiven Server
   klappt die Anmeldung mit dem Schlüssel nicht. Weil der Fingerabdruck in der gemeinsamen Datenbank
   steht, meldet die Karte dort „von Hand entfernt oder geändert“, was nicht stimmt. „Entfernen“ wirkt
   nur an einem Server; am anderen **bleibt der Zugang bestehen**.
2. **Bekannte Hosts:** Jeder Server hat einen eigenen Host-Schlüssel. Über denselben Namen oder die gemeinsame
   Adresse warnt SSH nach dem Tausch vor einem möglichen Angriff. Wer sich angewöhnt, das wegzuklicken, übersieht
   den echten Fall.
3. **Laufende Sitzungen:** Mit dem Tunnel endet jede SSH-Sitzung darüber. Das Browser-Terminal schließt mit
   klarer Meldung. Sitzungen lassen sich nicht auf den anderen Server mitnehmen.
4. **Offener Zugang:** Frist und Zustand stehen in der Datenbank und wären nach dem Tausch da; der
   SSH-Port des anderen Servers kann aber abweichen.

**Kein Problem:** SFTP. Schlüssel und Fingerabdruck der Gegenstelle liegen in der Datenbank. Nur eine Firewall
der Gegenstelle muss beide Server zulassen.

## 3. Ziel und Umfang

Im Verbund funktioniert der SSH-Zugang wie am Einzelserver, auch nach einem Rollentausch, und
Entziehen wirkt sicher an **beiden** Servern.

**Nicht dabei:** Sitzungen übernehmen, private Schlüssel speichern, Host-Schlüssel zwischen den Servern
kopieren, SSH-Zugriff auf andere Geräte, Zugang zum Zeugen, Änderungen am SSH-Dienst.

## 4. Lösung

- **Schlüssel an beiden Servern:** Erzeugen, Übernehmen und Entfernen gehen als Auftrag über den
  vorhandenen gesicherten Kanal von `pdh-ha` an den Partner; dessen Agent schreibt selbst und meldet den
  Stand zurück. Ist der Partner aus, steht dort „steht noch aus“ und der Auftrag wird nachgeholt.
- **Nicht über die Datenbank:** Trüge jeder Server ein, was dort steht, bekäme jeder mit
  Schreibzugriff auf die Datenbank einen Zugang zu beiden Servern.
- **Host-Schlüssel anzeigen, nicht teilen:** Die Karte zeigt die öffentlichen Host-Schlüssel **beider** Server
  als fertige Zeilen für `known_hosts`. SSH erlaubt mehrere je Name; die Warnung bleibt aus und
  erscheint nur noch, wenn wirklich etwas nicht stimmt.
- **Zugang über Cloudflare:** ein Name, immer der aktive Server. Nach einem Tausch prüft der neue aktive
  Server Port, SSH-Dienst und Access. Stimmt etwas nicht, schließt er den Zugang und meldet es.
- **Ehrliche Texte:** „Am anderen Server eingetragen, hier noch nicht“ statt „von Hand entfernt“.

## 5. Bedienung (neuer Rahmen)

Server-Einstellungen → Cloudflare-Tunnel → Karte „SSH-Zugang“. Statt der Sperre „im Verbund später“:
je Server eine Zeile mit Rolle, SSH-Dienst, Schlüssel (eingetragen / steht noch aus / entfernt) und
Host-Fingerabdruck. Vor einem Rollentausch oder Verbund-Update steht der Hinweis, dass SSH-Sitzungen
abbrechen, samt den gerade offenen Browser-Terminals; echte SSH-Sitzungen kennt das PDH nicht. Tipp im
Handbuch: lange Arbeiten in `tmux` starten, dann laufen sie auf dem Server weiter.

## 6. Rechte, Sicherheit, Widget

- **Kein neues Recht.** Schalten: `system.ssh` und „Cloudflare verwalten“; Schlüssel zusätzlich
  `services.terminal`; alles nur „überall“ und mit Kennwort. Abteilungen gibt es hier nicht, der Zugang
  betrifft den ganzen Server.
- Access bleibt Pflicht, nur eingetragene E-Mail-Adressen, Frist wie bisher.
- Aufträge an den Partner nur vom aktiven Server, an die laufende Rolle gebunden und nur einmal gültig.
  Der Partner prüft den Schlüssel erneut wie heute der Agent und ändert nur Zeilen, die das PDH angelegt hat.
- **Entziehen hat Vorrang:** Solange ein Schlüssel am Partner noch steht, bleibt eine Warnung sichtbar.
  Eine nachgeholte Eintragung darf ein späteres Entfernen nie rückgängig machen.
- Jede Änderung steht im Verlauf mit Person, Zeit und Server und geht als Meldung an die Berechtigten.
- **Widget** „Server-Zugänge“: SSH offen bis …, Schlüsselstand je Server, letzte Terminal-Sitzungen; nur für
  Personen, die auch die Karte sehen.

## 7. Datenmodell (grob)

Kleine Tabelle `ssh_key_nodes` (Server, Fingerabdruck, Soll, Ist, Zeit) statt des einen gemerkten Werts;
öffentliche Host-Schlüssel je Server aus dem Lebenszeichen von `pdh-ha`. Nie private Schlüssel.

## 8. Etappen

1. **Ehrlicher Stand:** richtige Texte, Host-Schlüssel beider Server, Hinweis vor dem Rollentausch.
2. **Schlüssel an beiden Servern** eintragen und entfernen, mit Nachholen; Widget.
3. **SSH über Cloudflare im Verbund** freigeben.
4. Nur auf Wunsch: gezielter Zugang zum passiven Server (Frage 3).

Prüfung im Labor-Verbund mit Attrappe für Cloudflare: Tausch bei offenem Zugang, Partner aus,
Entfernen während der Partner aus ist. Danach Probe am echten Cloudflare-Konto; sie steht auch für den
Einzelserver noch aus und sollte **vor** Etappe 3 erfolgen.

## 9. Risiken

- **Ein Schlüssel öffnet beide Server.** Das ist gewollt, vergrößert aber den Schaden bei Verlust. Deshalb gilt
  er weiter ab Werk nur für Verbindungen über den Tunnel, nicht direkt aus dem Netz.
- **Partner dauerhaft weg:** Ein entfernter Schlüssel steht dort weiter, bis der Server zurückkommt. Die Karte
  nennt den Befehl zum Löschen von Hand.
- **Beide Server gestört:** Dann läuft auch die Frist nicht. Es bleibt der Schutz durch Access; der Zugang ist
  im Cloudflare-Konto zu schließen. SSH über Cloudflare ist kein Ersatz für den Zugang vor Ort.
- **Verschiedene Versionen** während eines Updates: Kennt der Partner den Auftrag nicht, bleibt er offen.

## 10. Offene Fragen

**1. Soll ein Schlüssel an beiden Servern gelten?**
- a) Ja, Eintragen und Entfernen immer an beiden **(Empfehlung)**
- b) Je Schlüssel wählbar: dieser Server oder beide
- c) Nein, wie heute je Server von Hand, nur mit richtigen Texten

**2. Was geschieht mit einem offenen Cloudflare-Zugang bei einem Rollentausch?**
- a) Er bleibt bis zur ursprünglichen Frist offen, der neue Server prüft ihn und meldet es **(Empfehlung)**
- b) Er wird immer geschlossen und muss neu freigeschaltet werden
- c) Bei geplantem Tausch bleibt er offen, bei einem Ausfall wird er geschlossen

**3. Soll auch der passive Server über Cloudflare erreichbar sein?**
- a) Nein, nur der aktive; den passiven erreicht man im Firmennetz oder über VPN **(Empfehlung)**
- b) Ja, mit eigenem Tunnel und Namen je Server (eigenes, größeres Paket)

**4. Soll „bis ich ausschalte“ im Verbund erlaubt sein?**
- a) Nein, im Verbund höchstens 24 Stunden **(Empfehlung)**
- b) Ja, wie am Einzelserver mit zweiter Bestätigung
