# Cloudflare WARP im PDH – Entwurf

Stand: 30.12.2026 · Zweig `cloudflare-warp` · Status: **bestätigt am 30.12.2026, „Probe zuerst“** · Ergebnis der Probe in Abschnitt 17

**Wunsch des Anwenders:** WARP für alle drei Zwecke, neben Tailscale nutzbar, gleich bauen.

1. Geräte (Handy, PC, Terminal) mit der Cloudflare-App erreichen das PDH von außen.
2. Der Server selbst hängt am Cloudflare-Netz, auf Wunsch mit seinem Netz dahinter (Standorte verbinden).
3. Das Datennetz (Fremddatenbanken im Werk) bekommt Cloudflare als zweiten Weg neben Tailscale.

Fachliche Angaben kommen aus den offiziellen Seiten in Abschnitt 16, abgerufen am 30.12.2026. Was dort nicht steht, ist mit „nicht belegt“
gekennzeichnet und in Abschnitt 15 gesammelt.

## 1. Ergebnis zuerst

- **Zweck 1 geht ohne neue Software am Server.** Der vorhandene Cloudflare-Tunnel bekommt einen zweiten Namen, davor steht eine Zugriffsregel, die
  nur Geräte der eigenen Cloudflare-Organisation durchlässt. Das ist Etappe 1.
- **Direkt auf dem Server wird der Cloudflare-Client nicht installiert.** Cloudflare rät davon ab, Tailscale und den eigenen Client auf demselben
  Rechner zu betreiben [Q1], und der Client stellt dort Wege, DNS und Firewall um [Q1] [Q2].
- **Für Zweck 2 und 3 läuft er in einem abgeschotteten Container** mit eigenem Netz. Wege, DNS und Firewall des Servers bleiben unverändert, Tailscale
  läuft daneben weiter. Ob das im Alltag hält, zeigt zuerst eine Laborprobe (Etappe 3). Scheitert sie, werden Etappe 3 bis 6 nicht gebaut.
- **Auf Handys geht nur eines zur Zeit.** iOS und Android erlauben nur ein VPN gleichzeitig [Q3]. „Beides nutzbar“ heißt dort: beide Apps sind
  installiert, die Person schaltet um.
- **Verbund, SSH, Spiegelung, gemeinsame Adresse und Zeuge laufen nie über Cloudflare WARP.**

## 2. Namen

Cloudflare hat umbenannt. Im PDH steht der heutige Name, „WARP“ als Suchwort dahinter.

| Bekannt als | Heute | Bedeutung |
|---|---|---|
| WARP-Client | Cloudflare One Client [Q4] | Programm für Windows, macOS, Linux |
| WARP-App am Handy | Cloudflare One Agent [Q5] | App für iOS und Android; die App „1.1.1.1“ reicht für die Organisation nicht mehr |
| WARP Connector | Cloudflare Mesh, „Mesh-Node“ [Q6] | Linux-Rechner, der sich und auf Wunsch sein Netz anschließt; **Beta** [Q7] |
| cloudflared | unverändert | der Tunnel, den das PDH heute einrichtet |

## 3. Was gleichzeitig geht

| Wo | Tailscale und Cloudflare zugleich? | Was das PDH vorsieht |
|---|---|---|
| Server | Am selben Rechner nennt Cloudflare das „unvorhersehbar“ und rät, den anderen Client abzuschalten [Q1]. Eine zweite Seite erlaubt es mit den meisten VPN, wenn Wege und DNS getrennt sind [Q8] | nicht am Server, nur im Container (Abschnitt 6) |
| Handy, Tablet | nein, das Betriebssystem erlaubt nur ein VPN [Q3] | Anleitung „Umschalten“ |
| PC | nur mit sauber getrennten Wegen [Q8]; die Mesh-Seite rät auch bei Geräten ab [Q1] | empfohlen: ein Client zur Zeit. Wer beide braucht: Einstellung unten, auf eigene Probe |
| Terminal | wie PC | je Terminal genau ein Weg |

**Einstellung für Geräte (Anleitung im PDH):**

- Split-Tunnel im Modus **Include**: Nur die genannten Ziele laufen über Cloudflare, alles andere bleibt, wie es ist [Q9]. Nie die ganze Verbindung
  umlenken.
- In die Liste gehören der interne PDH-Name, die Anmeldeseite `<team>.cloudflareaccess.com` und der Anmeldedienst [Q9].
- Wechselt jemand den Modus, setzt Cloudflare die Liste auf die Vorgabe zurück [Q9]. Deshalb vorher abschreiben; das PDH zeigt diesen Hinweis.

**Adressen, die sich überschneiden:** Tailscale nutzt `100.64.0.0/10` [Q10]. Darin liegen auch die Geräteadressen von Cloudflare
(`100.96.0.0/12`) und dessen Dienstadressen (`100.64.0.0/12`) [Q11]. Tailscale verwirft unter Linux Pakete aus diesem Bereich, die nicht über seine
eigene Schnittstelle kommen [Q12]. Daraus folgen zwei feste Regeln:

1. Cloudflare-Adressen erscheinen nie auf dem Server selbst, nur im Container.
2. Das PDH erkennt den Weg nie allein an einer Adresse aus diesem Bereich (Abschnitt 5).

## 4. Zweck 1: Geräte erreichen das PDH

### 4.1 Aufbau

```
Gerät mit Cloudflare-App
  → Cloudflare: Zugriffsregel (Person erlaubt UND Gerät der eigenen Organisation)
  → vorhandener Tunnel (cloudflared am aktiven Server)
  → PDH prüft den Nachweis selbst → normale PDH-Anmeldung samt zweitem Faktor
```

- **Eigener Name**, z. B. `intern.firma.example`, zusätzlich zum bisherigen. KI-Zugang, PDH-App und Mitteilungen bleiben am bisherigen Namen.
- Der Name hat genau eine Ebene unter der Domain. Nur dafür gilt das kostenlose Zertifikat von Cloudflare [Q13]. Der Browser sieht also echtes
  https ohne Warnung.
- **Zugriffsregel:** Erlauben, wenn die Person auf der Liste steht **und** die Prüfung „Gateway“ besteht. Diese lässt nur Geräte der eigenen
  Organisation zu; die ähnliche Prüfung „WARP“ ließe auch die private App durch [Q14] und wird nicht verwendet.
- „Gateway“ wird bei jeder Anfrage neu geprüft, nicht nur beim Anmelden [Q15]. Ein ausgetragenes Gerät ist damit auch in einer laufenden Sitzung
  ausgesperrt.
- Cloudflare ersetzt die PDH-Anmeldung nicht. Konto, Rechte und zweiter Faktor gelten unverändert.

### 4.2 Was das PDH anlegt, was es nur prüft

| Legt das PDH an (Knopf) | Prüft und erklärt das PDH nur |
|---|---|
| Geräteprüfung „Gateway“, falls sie fehlt | wer Geräte anmelden darf (Einschreiberegel) |
| Zugriffsregel und Access-Anwendung | Geräteprofil und Split-Tunnel |
| Ziel im vorhandenen Tunnel | Gateway-Proxy |
| DNS-Eintrag | Zahl der belegten Plätze |

Die rechte Spalte gilt für das ganze Cloudflare-Konto und damit auch für Dinge außerhalb des PDH. Das PDH ändert sie nicht (Abschnitt 14).
Zugriffsregeln werden als wiederverwendbare Regeln angelegt, wie Cloudflare es heute vorsieht; die heutige Funktion im PDH legt noch
app-gebundene an und wird dafür ergänzt.

**Reihenfolge beim Einschalten:** Access-Anwendung mit Regel → Ziel im Tunnel → DNS-Name → Probe von außen ohne Nachweis (muss abgewiesen werden) →
erst dann „eingeschaltet“. Scheitert ein Schritt, wird rückwärts abgebaut. Beim Ausschalten: DNS-Name → Ziel im Tunnel → Anwendung und Regel.

### 4.3 Kosten und Plätze

Bis 50 Benutzer kostenlos, danach 7 $ je Benutzer und Monat [Q16]. Ein Platz wird bei der ersten Anmeldung belegt und bleibt es, bis er entfernt
wird; sind alle belegt, kommt niemand Neues hinein [Q17]. Das PDH zeigt „belegt / vorhanden“ und warnt ab 80 %. Dienst-Token für Terminals belegen
keinen Platz [Q18].

## 5. Wer darf hinein, und wie das PDH den Weg erkennt

### 5.1 Der Nachweis

Cloudflare gibt jeder zugelassenen Anfrage einen signierten Nachweis mit (`Cf-Access-Jwt-Assertion`). Das PDH prüft ihn bei jeder Anfrage an den
internen Namen selbst [Q19]:

- Signatur mit den öffentlichen Schlüsseln der eigenen Organisation (nur RS256),
- Aussteller = eigene Organisation, Empfänger = Kennung genau dieser Anwendung,
- noch gültig, und die Anfrage kommt vom lokalen Tunnel.

Fehlt etwas oder stimmt es nicht, gibt es an diesem Namen keine Seite, auch keine Anmeldeseite. Dass die Kopfzeile vorhanden ist, zählt nie. Die
Schlüssel werden zwischengespeichert; Cloudflare wechselt sie alle sechs Wochen, der alte gilt noch sieben Tage [Q19]. Zusätzlich verlangt
cloudflared den Nachweis schon am Tunnel („Protect with Access“).

Der Nachweis sagt, welche Anwendung zugelassen hat, nicht, welche Regel sie hat. Das PDH liest deshalb die Regel regelmäßig nach. Hat sie jemand bei
Cloudflare gelockert, steht der Zugang auf „Regel geändert“, und Anfragen zählen nur noch als gewöhnlicher Zugriff von außen.

### 5.2 Herkunft

Neue Herkunft **„Cloudflare-Gerät“** neben direkt, Tailnet, Cloudflare und fremd. Sie zählt:

- immer als **außerhalb**, nie als Betriebsnetz und nie als Kartennetz,
- **nie als Tailnet**, auch wenn die Adresse im gemeinsamen Bereich liegt.

Einzige Ausnahme beim Kartenleser: ein gekoppeltes Terminal nach Abschnitt 5.4. Auch dort bleibt die Herkunft „außerhalb“.

Verkehr aus dem Container (ab Etappe 3) kommt über einen eigenen Eingang ins PDH (Unix-Socket), nicht über den normalen Port. Der Eingang selbst
bestimmt die Herkunft. Aus dem Netz des Containers sperrt die Firewall des Servers alle übrigen Ports.

### 5.3 Die einzelnen Regeln

| Thema | Festlegung |
|---|---|
| Zweiter Faktor | gilt wie bei jedem Zugriff von außen; das Cloudflare-Gerät ersetzt ihn nicht |
| Passkeys | gelten je Name. Für den internen Namen muss jede Person einen eigenen anlegen; die Seite weist darauf hin |
| Anmeldung über Microsoft o. Ä. am PDH | der interne Name muss beim Anbieter als weitere Adresse eingetragen sein |
| Terminal ohne Person | eigenes Dienst-Token je Terminal (Etappe 2) |
| „Karten nur über das Tailnet“ | bleibt die Vorgabe; zusätzlich wählbar: gekoppelte Terminals über Cloudflare (Abschnitt 5.4) |
| PDH-App | bleibt am bisherigen Namen; ob sie mit der vorgeschalteten Anmeldung zurechtkommt, ist nicht erprobt |
| Gesperrte Person | Sperre im PDH wirkt sofort. Das PDH nimmt sie auch aus der eigenen Zugriffsregel; ihr Gerät und ihren Platz trägt der Verwalter bei Cloudflare aus |

### 5.4 Karten am Terminal über Cloudflare (Etappe 2)

**Entschieden:** Karten gehen auch über Cloudflare, aber nur an Terminals, die im PDH gekoppelt sind und einen eigenen Cloudflare-Zugang haben.
Betriebszeiten spielen keine Rolle.

Aus dem Schalter „Karten nur über das Tailnet“ werden zwei Stufen:

- **Nur Tailnet** (Vorgabe, wie heute),
- **Tailnet oder gekoppeltes Terminal über Cloudflare**.

Wer den Schalter heute an hat, bleibt auf „Nur Tailnet“, bis ein Verwalter umstellt. Handys, PCs und Terminals ohne eigenen Cloudflare-Zugang sind
in beiden Stufen ausgeschlossen.

**Als sicherer Weg zählt Cloudflare nur, wenn alle fünf Punkte zugleich stimmen:**

| Nr. | Punkt | Woran das PDH es erkennt |
|---|---|---|
| 1 | Anfrage kam durch den eigenen Tunnel | Verbindung vom lokalen cloudflared, eigener Name nur für Terminals, z. B. `terminal.firma.example` |
| 2 | Cloudflare hat sie an genau dieser Anwendung zugelassen | signierter Nachweis nach 5.1 mit der Kennung der Terminal-Anwendung; sie kennt nur die Regel „Service Auth“ mit den angelegten Token |
| 3 | Es ist dieses Terminal | im Nachweis steht die Kennung des Dienst-Tokens (`common_name`) und keine Person (`sub` leer) [Q29]; genau diese Kennung ist beim Terminal eingetragen |
| 4 | Es ist im PDH gekoppelt | gültige Gerätesitzung **desselben** Terminals, nicht gesperrt |
| 5 | Die Regel bei Cloudflare ist unverändert | letzte erfolgreiche Prüfung höchstens 15 Minuten alt |

Fehlt ein Punkt, wird die Karte abgelehnt, mit Grund am Bildschirm und Eintrag im Protokoll. Passen Token und Gerätesitzung zu **verschiedenen**
Terminals, wird zusätzlich ein Verwalter benachrichtigt. Adresse und einfache Kopfzeilen spielen nie eine Rolle, weil jeder sie schreiben könnte.

- **Ein Token je Terminal**, nie gemeinsam. Laufzeit 90 Tage, das PDH erneuert vorher; den Überlapp beider Geheimnisse erlaubt Cloudflare [Q30].
- **Sperren** im PDH wirkt sofort, ohne auf Cloudflare zu warten. Danach löscht das PDH das Token auch dort.
- **Koppeln** geht wie heute nur mit Verwalter. Der Cloudflare-Zugang wird beim Koppeln übergeben und am Terminal nur für den Terminaldienst lesbar
  abgelegt.
- **Was der Nachweis nicht sagt:** Er belegt den Besitz des Zugangs, nicht das Gerät selbst. Greift in der Probe auch die Prüfung „Gateway“ zusammen
  mit einem Dienst-Token, kommt sie als sechster Punkt dazu.
- **Einschalten** der zweiten Stufe geht erst, wenn ein gekoppeltes Terminal in den letzten 10 Minuten so angekommen ist, wie heute beim Tailnet.
- Beim Bau von Etappe 2 werden Handbuch und `AGENTS.md` an die neue Regel angepasst.

## 6. Zweck 2 und 3: Mesh-Node im Container

### 6.1 Aufbau

```
Server (Wege, DNS, Firewall, Tailscale unverändert)
 ├─ PDH ── Unix-Socket ──┐
 └─ Container-Netz       │
     ├─ Mesh-Node (offizielles Abbild cloudflare/mesh)
     └─ Weiterleiter des PDH (gleiches Netz, feste Ziele)
```

- Das offizielle Abbild gibt es für amd64 und arm64. Es braucht `NET_ADMIN`, `NET_RAW`, `/dev/net/tun`, zwei Weiterleitungs-Schalter und einen
  Datenordner [Q20]. In der Probe lief der Dienst auch mit weggenommenen übrigen Rechten (Abschnitt 17.4). Alles gilt nur im Netz des Containers; **nie** `--network host`, nie `--privileged`.
- Der **Weiterleiter** ist ein kleines Programm des PDH im selben Netz. Er verbindet nur zu Zielen, die im PDH eingetragen sind (Adresse und Port),
  und lehnt alles andere ab. PDH und Weiterleiter sprechen über einen Unix-Socket, deshalb braucht es keine Wege und keinen offenen Port am Server.
- **Eigener Riegel** in einer eigenen nft-Tabelle: aus dem Container geht nichts zum Server, ins Betriebsnetz oder ins Tailnet, nur ins Internet.
  Ohne ihn erreicht ein Container ab Werk alles, was der Server erreicht. Regeln in den Ketten von Docker genügen nicht (Abschnitt 17.3).
- **Start nur über eine Einheit des PDH**, nicht über die Neustart-Regel von Docker: erst Riegel, dann Node, dann Weiterleiter. Startet der Node neu,
  startet der Weiterleiter mit.
- Eigener DNS-Eintrag für den Container, sonst übernimmt er den des Servers samt Tailnet-Namen.
- Der Schlüssel des Node liegt in einer Datei, die nur der Container liest, nie in den Docker-Einstellungen.
- Feste Version mit Prüfsumme, nie `latest`. Bedarf laut Cloudflare: mindestens 3 Prozessorkerne und 1 GB RAM [Q21]. Darunter warnt das PDH.
- Durchsatz laut Cloudflare 350 bis 750 Mbit/s je Node [Q21]. Für Datenbankabfragen genügt das.

**Warum nicht das Linux-Paket am Server?** Es ist für die Ubuntu- und Debian-Versionen des PDH verfügbar [Q21], stellt aber das DNS des Rechners um,
überschreibt eigene Wege und kann cloudflared stören [Q1]. Im Verbund träfe das Übernahme und Spiegelung. Der Gewinn wäre nur etwas Tempo.

### 6.2 Aussperrschutz

1. **Vorher messen:** Standardweg, DNS, Tailscale-Stand, SSH-Port, `/health`, Tunnel, im Verbund Spiegelung, gemeinsame Adresse und Zeuge.
2. **Wecker stellen, bevor etwas geändert wird.** Ein systemd-Wecker entfernt den Container nach fünf Minuten, auch nach einem Neustart. Muster:
   `pdh-static-ip` und `pdh-internet`.
3. Container starten, dieselben Punkte noch einmal messen. Jede Abweichung baut sofort zurück.
4. Die Seite verlangt **„Zugang behalten“**. Ohne diese Bestätigung kommt der alte Stand zurück.
5. Der Notausgang steht auf der Seite und im Handbuch: ein Befehl an der Konsole, der nur den Container entfernt.

Nutzt der Server einen Tailscale-Ausgang („Exit Node“), liefe auch der Container darüber. Dann lehnt das PDH das Einschalten mit Begründung ab.

### 6.3 Einstellungen bei Cloudflare

Ein Mesh-Node braucht im Konto: Einschreiberegel, ein Profil im Modus Include, eindeutige Geräteadressen und den Gateway-Proxy [Q22]. Das PDH liest den Stand,
zeigt ihn als Prüfliste und lässt erst danach einrichten. Private Wege stehen anfangs **allen** angemeldeten Geräten offen [Q23]. Deshalb ist die
Sperrregel „alles verbieten, einzelnes erlauben“ Pflichtpunkt der Prüfliste, ohne sie gibt es keine Freigabe.

### 6.4 Datennetz (Zweck 3)

- Neuer Weg `mesh:<Ziel>` neben „direkt“, VPN und Tailscale. **Auswahl je Verbindung**, die Vorgabe bleibt, was heute eingetragen ist.
- Ein Ziel ist eine Adresse mit Port, z. B. eine Datenbank im Werk. Ganze Netze lassen sich hier nicht eintragen.
- Im Werk braucht es eine Gegenstelle: einen Mesh-Node oder einen Tunnel mit privatem Weg. Das PDH liefert eine Anleitung, richtet dort aber nichts ein.
- Verschlüsselung und Name der Datenbank prüft das PDH weiter gegen den eingetragenen Rechner, nicht gegen die Brücke.
- **Kein stilles Ausweichen** auf einen anderen Weg. Fällt Cloudflare aus, meldet die Verbindung einen Fehler; umgestellt wird von Hand.

### 6.5 Netz des Servers freigeben (Zweck 2)

Andere Standorte erreichen über den Node einzelne Ziele im Betriebsnetz. Freigegeben wird je Ziel (Adresse und Port). Ganze Netze gibt
es nicht (entschieden). Nie freigebbar sind die Server des Verbunds selbst, die gemeinsame Adresse, der Zeuge, SSH und die
PDH-Datenbank. Überschneiden sich Netze zweier Standorte, lehnt das PDH ab; getrennte virtuelle Netze sind nicht Teil dieses Entwurfs.

## 7. Verbund

| Teil | Aktiver Server | Passiver Server | Zeuge |
|---|---|---|---|
| Tunnel mit internem Namen (Etappe 1) | läuft wie heute | aus wie heute | – |
| Mesh-Node (ab Etappe 5) | läuft | Abbild bereit, Container aus | nie |
| Spiegelung, SSH, `pdh-ha`, gemeinsame Adresse | nie über Cloudflare WARP | nie über Cloudflare WARP | nie |

- **Etappe 1 braucht im Verbund nichts Neues:** `pdh-ha` startet cloudflared heute schon nur am aktiven Server. Die Prüfung des Nachweises liest
  ihre Angaben aus der Datenbank, sie ist also auf beiden gleich.
- **Zwei Nodes, einer läuft.** Jeder Server hat einen eigenen Node. Beim Rollentausch stoppt der alte, danach startet der neue.
- **Warum nicht die Ausfallsicherung von Cloudflare?** Dort entscheidet Cloudflare, welche Seite aktiv ist, unabhängig von der Rolle im PDH. Sie gilt nur für
  freigegebene Netze, nicht für die eigene Adresse des Nodes [Q24]. Beide Seiten könnten verschieden entscheiden.
- **Folge:** Freigegebene Ziele (Etappe 6) hängen am Node. Beim Rollentausch muss das PDH den Weg bei Cloudflare umhängen. Das geschieht nach der
  Übernahme mit fester Frist. Klappt es nicht, bleibt die Freigabe weg und wird gemeldet.
- Cloudflare **hält den Rollentausch nie auf**. Ein Fehler am Container ist eine Meldung, kein Grund für oder gegen eine Übernahme.
- Bis Etappe 5 ist der Node im Verbund gesperrt, mit Hinweis auf der Seite.

## 8. Zusatzfunktion: ab Werk aus, nur Eigenes anfassen

- Ohne Einrichtung kein Container, kein Abruf bei Cloudflare, keine Meldung. Das PDH läuft vollständig ohne.
- **Eigen** ist nur, was doppelt belegt ist: gespeicherte Kennung **und** Kennzeichen „PDH: WARP“ bei Cloudflare; beim Tunnel zusätzlich die Kennung der
  Anwendung am Ziel. So arbeitet heute der SSH-Zugang (`sshScan`).
- Gibt es den Namen, die Anwendung oder den Weg schon von anderer Seite, bricht das PDH ab und nennt den Fund. Es übernimmt und überschreibt nichts.
- **Ausschalten räumt auf:** Zugang schließen, Container, Datenordner und Token löschen, dann das Eigene bei Cloudflare. Unklares bleibt stehen und wird
  gemeldet. Ist Cloudflare nicht erreichbar, bleibt der Auftrag offen und wird wiederholt.
- **Bedingungen von Cloudflare:** Wer installiert, nimmt sie für seine Organisation an [Q25]. Das PDH liefert deshalb nichts mit, lädt erst nach einem
  Häkchen direkt von Cloudflare und speichert, wer wann zugestimmt hat. Ob Mitliefern erlaubt wäre, ist nicht belegt.
- **Datenschutz:** Der Verkehr läuft über Cloudflare, nicht direkt von Gerät zu Gerät. Namen, E-Mail-Adressen und Geräteangaben liegen dort. Das steht
  auf der Seite vor dem Einschalten; Betriebsrat und Datenschutz vorher klären.

## 9. Proxy und Firewall davor

Neue Einträge der Freigabeliste, nur sichtbar, wenn die Funktion an ist. Alle gelten als „nicht aufbrechen“.

| Von | Ziel | Port |
|---|---|---|
| Server, Tunnel (vorhanden) | `region1/region2.v2.argotunnel.com` | 7844 TCP und UDP [Q26] |
| Server, Nachweis prüfen (neu) | `<team>.cloudflareaccess.com` | 443 TCP |
| Mesh-Node und Geräte | `api.devices.cloudflare.com` | 443 TCP [Q27] |
| Mesh-Node und Geräte | `162.159.197.0/24`, `2606:4700:102::/48` | 443 UDP; Ausweich 500, 1701, 4500, 4443, 8443, 8095 UDP und 443 TCP [Q27] |
| Server, Abbild laden | Docker Hub | 443 TCP |

- Das Abrufen der Schlüssel und das Laden des Abbilds folgen dem eingetragenen Proxy (Internetzugang Etappe 2).
- Der Node selbst braucht eine direkte Freigabe. Ob er über einen HTTP-Proxy arbeitet, ist nicht belegt; das PDH verspricht es nicht.
- „Verbindung prüfen“ bekommt die neuen Ziele. Bei UDP meldet es nur „nicht prüfbar“, wenn keine Antwort kommt, nie „gesperrt“.

## 10. Rechte, Seite, Widget, Pflege

- **Recht `system.warp`** (einrichten, ändern, ausschalten), ab Werk nur für Administratoren, zusätzlich zu `system.cloudflare`. Ansehen mit
  `system.network`. Einordnen in `hierarchy.go` und `twofa.go` (ohne zweiten Faktor gesperrt). Einschalten und Freigaben verlangen das Kennwort.
- **Rechte des Cloudflare-Schlüssels je Etappe** [Q28]:

  | Etappe | Zusätzlich zu Tunnel, DNS und Zone wie heute |
  |---|---|
  | 1 | Access: Apps and Policies Edit, Access: Device Posture Edit, Access: Organizations Read; für Prüfliste und Plätze lesend Zero Trust Read, Access: Users Read (ohne sie steht dort „nicht lesbar“) |
  | 2 | Access: Service Tokens Edit |
  | 3 | Cloudflare One Connector: WARP Edit |
  | 6 | Cloudflare One Networks Edit |

  Das PDH prüft vorher, was fehlt, und nennt es beim Namen. Wer Etappe 1 nutzt, braucht die weiteren Rechte nicht.
- **Seite** „Netzwerk → Cloudflare-Geräte“ neben „Tailnet“, nur neuer Rahmen: Stand, Prüfliste, Zugang, Personen, Terminals, später Node und Ziele.
  Aktionen im Menüband, ohne Recht ausgegraut.
- **Widget** „Cloudflare-Geräte“: Zugang an oder aus, Regel unverändert, belegte Plätze, Node verbunden. Gleiche Sicht wie die Seite.
- **Protokoll:** Einrichten, Ändern, Freigeben, Ausschalten mit Person. Das Protokoll des Containers wird Quelle unter „Protokoll ansehen“; Token werden vor der Anzeige entfernt.
- **Meldungen** an Verwalter: Regel geändert, Token läuft in 30 Tagen ab, Node länger als 10 Minuten getrennt, Plätze knapp.
- **Updates des Node** über die vorhandene Mechanik der Zusatzdienste: Knopf, vorher Prüfung, danach Messung wie in 6.2, sonst zurück. Der Node trennt dabei
  kurz. Im Verbund zuerst der passive Server.
- **Handbuch:** eigenes Kapitel mit „So geht's“ für Handy, PC, Terminal, Umschalten zwischen Tailscale und Cloudflare, Notausgang. Dazu
  Änderungsprotokoll und vier Übersetzungen.
- **Migrationen:** Nummern erst beim Bau vergeben, andere Zweige sind bereits weiter als `main`.

## 11. Was auf keinen Fall passieren darf

- Der Server ist nach dem Einschalten nicht mehr erreichbar.
- Verbundverkehr läuft über Cloudflare, oder eine Störung dort löst eine Übernahme aus.
- Der interne Name ist erreichbar, ohne dass die Zugriffsregel greift.
- Ein Gerät über Cloudflare zählt als Betriebsnetz oder Tailnet.
- Das PDH ändert oder löscht etwas bei Cloudflare, das es nicht angelegt hat.
- Der Mesh-Node läuft auf beiden Servern zugleich.

## 12. Etappen

Jede Etappe ist eine eigene Version mit eigener Prüfung. Labor heißt: ohne Cloudflare-Konto, gegen eine nachgebaute Schnittstelle.

| Etappe | Umfang | Prüfung im Labor | Nur mit echtem Konto |
|---|---|---|---|
| **1 Geräte über den vorhandenen Tunnel** | interner Name, Access-Anwendung und Regel, Nachweis prüfen, Herkunft „Cloudflare-Gerät“, Prüfliste, Seite, Widget, Recht, Handbuch, Ausschalten | nachgebaute Cloudflare-Schnittstelle samt Fehlern mitten im Ablauf; Nachweise mit falscher Signatur, falschem Empfänger, abgelaufen, mit Schlüsselwechsel; Herkunft nie Tailnet oder innen; Fremdes bleibt unberührt | Handy (iOS, Android), PC, Gerät ohne App und mit privater App (beide abgewiesen), ausgetragenes Gerät, Rollentausch |
| **2 Terminals ohne Person** | Dienst-Token je Terminal, Koppeln, Erneuern, Sperren, Ablaufwarnung; Karten nach 5.4 | Zuordnung Token zu Terminal, Sperre wirkt sofort, vertauschte Token, Ablauf | Raspberry Pi mit Client; ob „Gateway“ zusammen mit einem Dienst-Token greift |
| **3 Mesh-Node am Einzelserver** | Machbarkeitsprobe (Laborteil erledigt, Kontoteil offen, Abschnitt 17), dann Container, Riegel, Wecker, Messung, Bestätigen, Ausschalten, Update, Anzeige; noch keine Ziele | Ersatz-Abbild: Wege, DNS und Firewall vorher und nachher gleich; Ausfall in jedem Schritt; Neustart während der Frist; Tailscale läuft weiter | echter Node neben Tailscale über mehrere Tage, Neustart, Update |
| **4 Datennetz über Cloudflare** | Weiterleiter, feste Ziele, Weg je Verbindung, Test-Knopf | PostgreSQL, SQL Server und MariaDB über den Weiterleiter; nicht eingetragene Ziele abgelehnt; Abriss mitten in der Abfrage; TLS-Name | Gegenstelle in einem zweiten Netz, Tempo |
| **5 Verbund** | Node je Server, Start und Stopp mit der Rolle, Update passiv zuerst | Rollentausch, harter Ausfall, hängendes Docker: Übernahme bleibt gleich schnell; nie zwei Nodes | Testverbund mit Konto, Rollentausch unter Last |
| **6 Netz des Servers freigeben** | einzelne Ziele, Sperrliste, Wege umhängen beim Rollentausch | verbotene Ziele, überschneidende Netze, Aufräumen nach Abbruch | zweiter Standort |

**Abbruchpunkt:** Zeigt der Kontoteil der Probe Störungen an Tailscale, DNS oder Tunnel, wird nicht weitergebaut. Zweck 1 bleibt davon
unberührt; für Zweck 3 bleibt Tailscale der Weg.

**Reihenfolge der Einführung:** Testverbund, dann der eigene Server. Da Mesh noch Beta ist, Etappe 3 bis 6 auf dem eigenen Server erst nach mindestens
zwei Wochen ohne Störung im Testverbund bzw. im Labor.

## 13. Größte Risiken

| Risiko | Gegenmittel |
|---|---|
| Container-Weg neben Tailscale ist von Cloudflare nicht ausdrücklich freigegeben | Machbarkeitsprobe zuerst, Abbruchpunkt, Rückfallfrist |
| Mesh ist Beta, Ablauf und Preis können sich ändern | Zweck 1 hängt nicht daran; feste Version; abschaltbar |
| Kontoweite Einstellungen falsch gesetzt, dann erreichen Geräte zu viel oder nichts | Prüfliste mit Pflichtpunkten, Freigabe erst bei „alles grün“ |
| Der Schlüssel des PDH darf bei Cloudflare immer mehr | Rechte je Etappe, versiegelt gespeichert, Warnung bei zu weiten Rechten |
| Personen verwechseln die beiden Namen oder Apps | ein Name je Zweck, QR-Code, Umschalt-Anleitung |
| Ausfall bei Cloudflare | Betriebsnetz und Tailscale bleiben unabhängige Wege |

## 14. Entscheidungen des Anwenders (30.12.2026)

| Thema | Festlegung |
|---|---|
| Reihenfolge | erst die Probe im Labor, danach Etappe 1 |
| Anmeldung in der Cloudflare-App | Code per E-Mail |
| Karten am Terminal über Cloudflare | ja, nur an gekoppelten Terminals mit eigenem Cloudflare-Zugang; Betriebszeiten nicht verlangt |
| Andere Standorte | das PDH und einzeln freigegebene Ziele, keine ganzen Netze |

Nicht gefragt, es gilt die Empfehlung:

| Thema | Festlegung |
|---|---|
| Bisheriger öffentlicher Name | bleibt, wie er ist; der interne kommt dazu |
| Einstellungen für das ganze Cloudflare-Konto | das PDH prüft und erklärt nur, eingestellt wird von Hand |

## 15. Nicht belegt (vor dem Bau der jeweiligen Etappe klären)

- Freigabe von Cloudflare für Tailscale am Server und Mesh-Node im Container (Etappe 3); im Labor ohne Konto keine Störung, mit Konto offen
- Mindestversion des Linux-Kernels für den Client (3)
- Prüfung „Gateway“ zusammen mit einem Dienst-Token (2)
- Betrieb des Clients über einen HTTP-Proxy (3)
- Mindestversionen von iOS und Android (Handbuch, 1)
- Mitliefern oder Weitergeben des Clients (Lizenz; kein Rechtsrat)
- Welche Leserechte Prüfliste und Platzzahl genau brauchen (1)
- Preis von Mesh nach der Beta (3)
- PDH-App hinter der vorgeschalteten Anmeldung (nach 1)

## 16. Quellen

Abgerufen am 30.12.2026, in Klammern der Stand der Seite, soweit angegeben. `D` = `https://developers.cloudflare.com`,
`C` = `D/cloudflare-one/team-and-resources/devices/cloudflare-one-client`.

| Nr. | Quelle |
|---|---|
| Q1 | D/mesh/best-practices/ (16.09.2026) |
| Q2 | C/configure/route-traffic/client-architecture/ (30.11.2026) |
| Q3 | https://tailscale.com/docs/reference/faq/other-vpns (12.01.2026) |
| Q4 | C/ |
| Q5 | C/download/cloudflare-one-agent-migration/ (12.10.2026) |
| Q6 | D/mesh/concepts/ (16.09.2026) |
| Q7 | D/mesh/platform/ (16.09.2026) |
| Q8 | C/deployment/vpn/ (17.04.2026) |
| Q9 | C/configure/route-traffic/split-tunnels/ (12.10.2026) |
| Q10 | https://tailscale.com/docs/reference/ip-pool (12.01.2026) |
| Q11 | D/cloudflare-one/networks/routes/reserved-ips/ (12.10.2026) |
| Q12 | https://tailscale.com/docs/reference/netfilter-modes (29.12.2025) |
| Q13 | D/ssl/edge-certificates/universal-ssl/limitations/ (09.10.2026) |
| Q14 | D/cloudflare-one/reusable-components/posture-checks/client-checks/require-gateway/ (07.12.2026) und …/require-warp/ |
| Q15 | D/cloudflare-one/access-controls/policies/ (17.11.2026) |
| Q16 | https://www.cloudflare.com/plans/sase-zero-trust.md |
| Q17 | D/cloudflare-one/team-and-resources/users/seat-management/ (07.12.2026) |
| Q18 | D/cloudflare-one/glossary/ (17.04.2026), Eintrag „seat“ |
| Q19 | D/cloudflare-one/access-controls/applications/http-apps/authorization-cookie/validating-json/ (17.11.2026) |
| Q20 | D/mesh/guides/run-mesh-in-containers/ (29.10.2026) |
| Q21 | D/mesh/guides/run-mesh-on-linux/ (29.10.2026) |
| Q22 | D/mesh/get-started/ (16.09.2026) |
| Q23 | D/cloudflare-one/networks/connectors/cloudflare-tunnel/private-net/cloudflared/connect-cidr/ (12.10.2026) |
| Q24 | D/mesh/features/high-availability/ (16.09.2026) |
| Q25 | https://www.cloudflare.com/application/terms/ (18.10.2024) |
| Q26 | D/cloudflare-one/networks/connectors/cloudflare-tunnel/configure-tunnels/tunnel-with-firewall/ (17.12.2026) |
| Q27 | C/deployment/firewall/ (28.10.2026) |
| Q28 | D/fundamentals/api/reference/permissions/ (18.12.2026) |
| Q29 | D/cloudflare-one/access-controls/applications/http-apps/authorization-cookie/application-token/ |
| Q30 | D/cloudflare-one/access-controls/service-credentials/service-tokens/ |

## 17. Probe „Mesh-Node im Container neben Tailscale“ (30.12.2026)

### 17.1 Urteil

**Der Aufbau trägt. Ob der verbundene Node sich ebenso verhält, ist erst mit Konto entscheidbar.** Ohne Anmeldung baut der Client keine Verbindung auf
und ändert deshalb auch im eigenen Netz noch nichts. Bewiesen ist die Abschottung: Selbst eine absichtlich grobe Umlenkung im Container kam beim Server
nicht an. Etappe 1 hängt von alldem nicht ab und kann beginnen.

### 17.2 Aufbau

Nur im Docker-Labor auf dem Entwicklungsrechner, höchstens drei eigene Container zugleich: ein „Server“ (Ubuntu 24.04 mit systemd, Tailscale 1.106.6,
systemd-resolved, nginx, SSH, Docker, Ersatz für das PDH), ein eigenes Headscale 0.29.9 statt eines echten Tailnets und eine Gegenstelle darin.
Der Node lief im Docker des „Servers“: `cloudflare/mesh:2026.10.0`, Prüfsumme `sha256:19d8a76ab667…`. Darin steckt der Client 2026.8.2115, die
Linux-Pakete sind schon bei 2026.9.3927. Der Kern war der von WSL2 (6.18), nicht der eines echten Servers.

### 17.3 Gemessen, ohne Konto

| Prüfung | Ergebnis |
|---|---|
| Originalstart ohne Schlüssel | endet sofort mit Fehler, keine Endlosschleife |
| Client-Dienst ohne Anmeldung | läuft, rund 63 MB Speicher, 1 bis 3 % eines Kerns |
| Änderung im Netz des Containers | nur die mitgelieferte nft-Tabelle `mesh`; Routen, `ip rule` und DNS unverändert |
| Änderung am Server | nur Brücke, Route und Docker-Regeln des eigenen Netzes; Standardweg, `ip rule`, DNS und Tailscale gleich |
| **Nachbau** einer groben Umlenkung im Container (alles in den Tunnel, DNS verbogen, Rest gesperrt) | Server Zeichen für Zeichen gleich; Weiterleiter ging weiter |
| **Nachbau** einer Mesh-Leitung mit `100.96.0.0/12` neben Tailscale mit `100.64.0.0/10` | kein Konflikt; hinaus über Socket und herein über den eigenen Eingang gingen |
| Gleichzeitige Dauerprobe (Webseite, DNS, Tailnet, Internet) bei Start, Absturz, Docker-Neustart, Entfernen | 264 Runden, keine Störung; aus dem Tailnet 239 Abrufe, keiner gescheitert |
| Harter Absturz des Node | mit Docker-Neustartregel nach wenigen Sekunden wieder da, **aber in einem neuen Netz**; der Weiterleiter hängt dann am alten |
| Entfernen | alles Eigene weg, es bleibt eine leere `raw`-Tabelle von Docker |
| Wecker ohne Bestätigung | baut nach der Frist ab |
| Stromausfall während der Frist | nach dem Start holt der Wecker den Abbau nach, Stand wie vorher |

**Was daraus für den Bau folgt** (in 6.1 übernommen):

1. Ohne Riegel erreichte der Container PDH, SSH, Betriebsnetz und Tailnet. Das ist normales Docker-Verhalten.
2. Ein Riegel in `DOCKER-USER` hielt das Tailnet nicht zurück: Je nachdem, ob zuletzt Docker oder Tailscale gestartet ist, stehen die Regeln von Tailscale
   davor. Eine eigene nft-Tabelle, die früher greift, hielt in beiden Reihenfolgen.
3. Startet Docker den Node nach einem Neustart des Servers von selbst, läuft er **vor** dem Riegel. Deshalb startet ihn eine Einheit des PDH.
4. Das Abbild stimmt den Bedingungen von Cloudflare beim Anmelden selbst zu (`--accept-tos`). Das PDH holt die Zustimmung deshalb vor dem Start ein.
   In der Probe wurde nichts zugestimmt.

**Linux-Paket direkt am Server, nur zum Vergleich:** `cloudflare-mesh` 2026.9.3927.0 ließ sich auf Ubuntu 24.04, Ubuntu 26.04 und Debian 13
installieren (rund 190 bis 210 MB). Der Dienst startet automatisch mit dem Server, stand nach einem Absturz von selbst wieder auf und änderte
**ohne Anmeldung** am Netz nichts. Nach dem Entfernen war das Netz wie vorher. Wie es sich verbunden verhält, wurde nicht gemessen; es bleibt beim Nein aus 6.1.

### 17.4 Rechte des Containers

Der Dienst startete mit `cap-drop ALL` plus `NET_ADMIN`, `NET_RAW`, `SETUID`, `SETGID`, dazu `/dev/net/tun`, `no-new-privileges` und
schreibgeschütztem Abbild. Ohne `SETUID` und `SETGID` fehlt der mitgelieferte Nachrichtendienst (dbus). Ob das auch für die Verbindung reicht, zeigt erst
der Kontoteil; er versucht es eng und nimmt sonst die Rechte aus der Anleitung von Cloudflare [Q20].

### 17.5 Nur mit Konto messbar

- Anmelden, Verbinden, Zeit bis „verbunden“, Rückkehr nach Absturz mit derselben Adresse
- welche Routen, Regeln, nft-Tabellen und DNS-Einträge der verbundene Client im Container setzt
- ob der Weiterleiter neben den Firewall-Regeln des Clients arbeitet, hinaus und herein
- Tempo und große Pakete über Cloudflare
- Verhalten über Stunden neben Tailscale

Dafür liegt ein fertiges Skript außerhalb des Repositorys bereit, samt Anleitung. Es liest zwei Schlüssel aus einer Datei im Benutzerordner, misst,
schwärzt die Ausgabe und räumt auf. Ein Durchlauf ohne Konto mit nachgebauter Leitung war fehlerfrei, die Gegenprobe (fremde Route am Server) schlug an.
Der Weg mit echtem Schlüssel ist noch nicht gelaufen.

**Entscheidung danach:** Alles in Ordnung, dann Etappe 3 planen und den Node einige Tage im Labor laufen lassen. Störungen am „Server“ oder ein Weiterleiter,
der nicht durchkommt: Etappe 3 bis 6 entfallen.

### 17.6 Grenzen der Probe

Kein echter Server-Kern, kein cloudflared, kein Verbund, kein Raspberry Pi (nur amd64), IPv6 nur nebenbei. Diese Punkte gehören zur Prüfung von Etappe 3 und 5.
