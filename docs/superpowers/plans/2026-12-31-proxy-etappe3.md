# Proxy und Zertifikate, Etappe 3: Verbund (0.82.526)

Entwurf: `specs/2026-12-29-proxy-zertifikat-design.md`, Abschnitte 6, 10, 11. Keine Migration. Nicht dabei: eigenes Zertifikat des PDH (Etappe 4).

## Grundsatz

`pdh-ha` am aktiven Server führt den Auftrag, denn PDH und Update-Agent starten dabei neu. Geändert wird an jedem Server nur im Skript
`pdh-internet`, mit eigener Prüfung und eigenem Wecker. Fällt `pdh-ha`, der andere Server oder die Verbindung aus, nimmt jeder Server die
unbestätigte Änderung selbst zurück. Nichts davon hält eine Übernahme auf.

## Ablauf eines Auftrags

1. Die Seite ruft den Agenten wie bisher. Er baut den ganzen gewünschten Stand (`inet.Bundle`: Zertifikate, Proxy, Ausnahmen, Kennwort) und gibt
   ihn über den Socket an `pdh-ha`. Dort liegt er nur im Speicher.
2. `peer`: Stand an den passiven Server (gesicherter Weg des Verbunds, Amtszeit). Dessen Agent rendert eigene Dateien (eigener Port, eigene
   Adressen, eigene Paketserver) und wendet an, Frist 30 Minuten. `pdh-ha` liest den Fortschritt aus dem Lebenszeichen.
3. `self`: erst wenn der andere Server bestanden hat, derselbe Stand hier, Frist 5 Minuten.
4. `wait`: Die Person bestätigt oder nimmt zurück. `confirm`/`back`: zuerst hier, dann drüben; Versäumtes wird wiederholt.
5. Scheitert ein Schritt, gehen beide zurück.

„Angleichen“ schickt nur den hiesigen Stand an den anderen Server und bestätigt dort von selbst. Von selbst läuft es nur, wenn eine
**bestätigte** Änderung drüben allein wegen einer Unterbrechung fehlt, in derselben Amtszeit und einmal. Jede andere Abweichung zeigt die Seite
und wartet auf den Knopf: Wer am Server `pdh-internet aus` ruft, dem macht das PDH das nicht rückgängig.

**Ausfall des aktiven Servers nach der Bestätigung:** Der andere übernimmt und weiß nichts davon. Beide nennen danach dieselbe Kennung mit
verschiedenem Ausgang. Wartet einer noch, bestätigt `pdh-ha` ihn. Hat er schon wegen Zeitablauf zurückgenommen, bekommt der zurückgekehrte Server
einmal den Stand des aktiven, auch über die Amtszeit hinaus, und die Seite bittet, die Änderung neu einzutragen.

## Bausteine

| Teil | Inhalt |
|---|---|
| `internal/inet/node.go` | `Bundle`, `ReadBundle`, Vergleichskennung (nie aus dem Kennwort), `NodeInfo` fürs Lebenszeichen, `ClusterView` |
| `cmd/update-agent/internet_node.go` | `/v1/internet/node/{apply,confirm,revert,probe,nextcloud}` für `pdh-ha`; Weiterleitung der Wege der Seite; `/v1/internet/sync` |
| `internet_script.sh` | Verbund nur mit `verbund=1`; PDH nur neu starten, wenn es läuft; Nextcloud nur am aktiven Server, Merker unter `/etc/pdh/internet-nextcloud` (wird mit Nextcloud gespiegelt); Befehl `nextcloud` nach einer Übernahme |
| `cmd/pdh-ha/inet_*.go` | Auftrag, Schleife, Socket, gesicherter Weg, Sperre gegen Updates (keine Wartung: Der andere Server übernimmt nur, wenn dieser weg ist) |
| `internal/ha/mirror.go` | `/etc/pdh/internet/` wird nicht gespiegelt (jeder Server hat seinen Stand) |
| Web | Karte „Server im Verbund“, Schritte, „Angleichen“, Prüfergebnis beider Server, Anleitung Zeuge, Widget „Partner abweichend“ |

## Prüfung

Go-Tests mit zwei `pdh-ha` (Attrappen für Agent und Verbindung), Skripttests, Agent unter Linux, Labor `deploy/lab/proxy/labor-verbund.sh`
(zwei systemd-Server mit `pdh-ha`, Protokoll des Proxys: kein Verbundverkehr, Kennwort nirgends).
