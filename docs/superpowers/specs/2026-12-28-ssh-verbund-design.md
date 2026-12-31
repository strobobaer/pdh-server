# SSH im Verbund (Kurzentwurf, 28.12.2026)

**Status: bestätigt 28.12.2026**, Etappen 1 bis 3 mit 0.82.492 gebaut (Plan `plans/2026-12-28-ssh-verbund.md`), Etappe 4 mit 0.82.533 (Plan `plans/2026-12-31-ssh-verbund-etappe4.md`; Probe mit echtem Cloudflare steht aus). Stand: `main` 0.82.482, am Code gelesen, nicht an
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
4. **Offener Zugang:** Tunnel-Ziel, DNS-Name und Access-Anwendung liegen **bei Cloudflare**, nicht am Server. Sie
   überleben also auch den Ausfall: Sobald der neue aktive Server den Tunnel startet, führte derselbe Name
   zu **ihm**, obwohl ihn niemand dafür freigeschaltet hat.

**Kein Problem:** SFTP. Schlüssel und Fingerabdruck der Gegenstelle liegen in der Datenbank. Nur eine Firewall
der Gegenstelle muss beide Server zulassen.

## 3. Ziel und Umfang

Ein Schlüssel gilt an beiden Servern und lässt sich an **beiden** sicher entziehen. Der Zugang über
Cloudflare führt nur zum aktiven Server, ist höchstens 24 Stunden offen und **endet mit jedem Rollentausch**.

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
- **Zugang über Cloudflare:** ein Name, nur der aktive Server, im Verbund höchstens 24 Stunden („bis ich
  ausschalte“ entfällt dort).
- **Ehrliche Texte:** „Am anderen Server eingetragen, hier noch nicht“ statt „von Hand entfernt“.

### Offener Zugang beim Rollentausch: immer schließen

„Schließen“ heißt wie heute: Tunnel-Ziel, DNS-Name und die vom PDH angelegte Access-Anwendung bei Cloudflare
entfernen. Danach ist neu freizuschalten, mit Recht und Kennwort.

**Eine Freischaltung gehört zu einem Server und einer Amtszeit.** Beim Freischalten merkt sich das PDH beides; die
Amtszeit zählt `pdh-ha` bei jeder Übernahme hoch. Passt eines nicht mehr, ist die Freischaltung ungültig, auch wenn
die Rolle später zum ersten Server zurückkehrt oder die Frist noch liefe.

| Fall | Was geschieht |
|---|---|
| **Geplanter Tausch, Verbund-Update** | Der aktive Server schließt, **bevor** er die Rolle abgibt. Gelingt das nicht (Cloudflare nicht erreichbar), wird der Tausch nicht aufgehalten; der neue Server schließt. |
| **Harter Ausfall** | Der neue aktive Server schließt bei der Übernahme, möglichst vor dem Start des Tunnels, nicht erst beim nächsten 5-Minuten-Lauf. |
| **Datenbank hinkte beim Ausfall nach** | Er verlässt sich nicht auf seine Datenbank, sondern sieht auch **bei Cloudflare** nach und entfernt, was das PDH dort als SSH-Zugang angelegt hat (Kennzeichen „PDH: SSH“). Fremde Einträge bleiben. |
| **Cloudflare antwortet nicht** | Der Zugang gilt als „**wird noch geschlossen**“, nie als offen. Wiederholung jede Minute mit Warnung; bis zum Erfolg ist kein neues Freischalten möglich. Der Tunnel startet trotzdem, sonst wäre auch das PDH selbst von außen weg. |
| **Alter Server kommt zurück** | Er kommt als passiver Server ohne Tunnel zurück und gleicht seine Datenbank mit dem aktiven ab. Ein alter Stand „offen“ bewirkt nichts: Hintergrundläufe dürfen **nur schließen**, nie öffnen oder etwas bei Cloudflare neu anlegen. |
| **Alter Server wird wieder aktiv** | Neue Amtszeit, also ungültig: Auch er schließt zuerst. |

Laufende SSH-Sitzungen enden beim Tausch ohnehin mit dem Tunnel. Ein Neustart des aktiven Servers **ohne**
Rollentausch ändert nichts; der Zugang läuft bis zu seiner Frist.

## 5. Bedienung (neuer Rahmen)

Server-Einstellungen → Cloudflare-Tunnel → Karte „SSH-Zugang“. Statt der Sperre „im Verbund später“:
je Server eine Zeile mit Rolle, SSH-Dienst, Schlüssel (eingetragen / steht noch aus / entfernt) und
Host-Fingerabdruck. Beim Freischalten steht dabei: „Endet bei jedem Rollentausch, spätestens um …“.

Vor einem Rollentausch oder Verbund-Update steht der Hinweis: „Der SSH-Zugang über Cloudflare wird geschlossen und
ist danach neu freizuschalten“, samt den gerade offenen Browser-Terminals; echte SSH-Sitzungen kennt das PDH
nicht. Danach zeigt die Karte „geschlossen wegen Rollentausch am … um …“, und wer freigeschaltet hatte,
bekommt eine Meldung. Tipp im Handbuch: lange Arbeiten in `tmux` starten, dann laufen sie auf dem Server
weiter; nach dem Schließen erreicht man sie im Firmennetz oder, wenn dieser Server wieder aktiv ist, nach
neuem Freischalten.

## 6. Rechte, Sicherheit, Widget

- **Kein neues Recht.** Schalten: `system.ssh` und „Cloudflare verwalten“; Schlüssel zusätzlich
  `services.terminal`; alles nur „überall“ und mit Kennwort. Abteilungen gibt es hier nicht, der Zugang
  betrifft den ganzen Server.
- Access bleibt Pflicht, nur eingetragene E-Mail-Adressen. Die Höchstfrist von 24 Stunden prüft der Server, nicht
  nur die Auswahlliste; ein vor dem Einrichten des Verbunds unbegrenzt geöffneter Zugang wird geschlossen.
- **Im Zweifel zu:** Ist Rolle oder Amtszeit nicht sicher bekannt, wird nicht freigeschaltet.
- Aufträge an den Partner nur vom aktiven Server, an die laufende Rolle gebunden und nur einmal gültig.
  Der Partner prüft den Schlüssel erneut wie heute der Agent und ändert nur Zeilen, die das PDH angelegt hat.
- **Entziehen hat Vorrang:** Solange ein Schlüssel am Partner noch steht, bleibt eine Warnung sichtbar.
  Eine nachgeholte Eintragung darf ein späteres Entfernen nie rückgängig machen.
- Jede Änderung steht im Verlauf mit Person, Zeit und Server und geht als Meldung an die Berechtigten.
- **Widget** „Server-Zugänge“: SSH offen bis … / wird noch geschlossen / geschlossen wegen Rollentausch, Schlüsselstand je Server, letzte Terminal-Sitzungen; nur für
  Personen, die auch die Karte sehen.

## 7. Datenmodell (grob)

Kleine Tabelle `ssh_key_nodes` (Server, Fingerabdruck, Soll, Ist, Zeit) statt des einen gemerkten Werts;
öffentliche Host-Schlüssel je Server aus dem Lebenszeichen von `pdh-ha`. Nie private Schlüssel.

Zur Freischaltung (heute `ssh.cf.*` in `app_settings`) kommen: Server, Amtszeit, „wird noch geschlossen seit“ und
der Grund des letzten Schließens.

## 8. Etappen

1. **Ehrlicher Stand:** richtige Texte, Host-Schlüssel beider Server, Hinweis auf abbrechende Sitzungen vor dem
   Rollentausch. Die Sperre im Verbund bleibt.
2. **Schlüssel an beiden Servern** eintragen und entfernen, mit Nachholen; Widget.
3. **Schließen beim Rollentausch:** Bindung an Server und Amtszeit, Schließen vor dem Abgeben und bei der
   Übernahme, Nachsehen bei Cloudflare, Wiederholen, Meldung.
4. **SSH über Cloudflare im Verbund freigeben**, höchstens 24 Stunden. Erst wenn Etappe 3 geprüft ist.

Prüfung im Labor-Verbund mit Attrappe für Cloudflare, je Zeile der Tabelle in Abschnitt 4 ein Fall. Besonders:
aktiven Server hart ausschalten, später wieder einschalten und zurücktauschen – der Zugang bleibt zu. Dazu
Schlüssel entfernen, während der Partner aus ist. Danach Probe am echten Cloudflare-Konto; sie steht auch für
den Einzelserver noch aus und sollte **vor** Etappe 4 erfolgen.

## 9. Risiken

- **Ein Schlüssel öffnet beide Server.** Das ist gewollt, vergrößert aber den Schaden bei Verlust. Deshalb gilt
  er weiter ab Werk nur für Verbindungen über den Tunnel, nicht direkt aus dem Netz.
- **Partner dauerhaft weg:** Ein entfernter Schlüssel steht dort weiter, bis der Server zurückkommt. Die Karte
  nennt den Befehl zum Löschen von Hand.
- **Lücke nach einem Ausfall:** Antwortet Cloudflare dem neuen Server beim Aufräumen nicht, der Tunnel steht aber,
  ist der Name kurz weiter erreichbar. In dieser Zeit schützt Access (nur eingetragene Adressen) und die
  SSH-Anmeldung selbst. Die Karte sagt das offen und nennt den Weg, den Zugang im Cloudflare-Konto zu schließen.
- **Update aus der Ferne:** Wer ein Verbund-Update über diesen SSH-Zugang verfolgt, verliert ihn dabei. Das PDH im
  Browser bleibt der Weg, um neu freizuschalten.
- **Beide Server gestört:** Dann läuft auch die Frist nicht. Es bleibt der Schutz durch Access; der Zugang ist
  im Cloudflare-Konto zu schließen. SSH über Cloudflare ist kein Ersatz für den Zugang vor Ort.
- **Verschiedene Versionen** während eines Updates: Kennt der Partner den Auftrag nicht, bleibt er offen.

## 10. Antworten des Anwenders (28.12.2026)

1. **Schlüssel:** gilt immer an beiden Servern, Eintragen und Entfernen ebenso (1a → Abschnitt 4).
2. **Offener Zugang beim Rollentausch:** wird **immer geschlossen** und muss neu freigeschaltet werden (2b,
   abweichend von der Empfehlung → Abschnitte 4 bis 9, Etappe 3).
3. **Passiver Server:** über Cloudflare nicht erreichbar, nur im Firmennetz oder über VPN (3a). Ein eigener
   Tunnel je Server entfällt.
4. **Dauer:** im Verbund höchstens 24 Stunden (4a → Abschnitte 4 und 6).
