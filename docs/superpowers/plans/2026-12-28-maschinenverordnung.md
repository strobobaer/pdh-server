# Maschinenverordnung (EU) 2023/1230 in den Rechtsquellen (Bauplan, 28.12.2026)

**Gebaut mit 0.82.489 (vorläufige Nummer).** Vorgezogenes kleines Paket (Etappe 0) aus
`../specs/2026-12-28-rechtskataster-design.md`, Antwort 4a. Stand: `main` 0.82.482.

**Ziel:** Vor dem **20.01.2027** bietet Wissen → Rechtsquellen die neue Verordnung, das deutsche
Durchführungsgesetz und die alte Richtlinie (für Altmaschinen) als Vorschlag an. Nichts wird überschrieben.
**Keine Rechtsberatung:** Welche Fassung für eine bestimmte Maschine gilt, entscheidet der Betrieb.

**Umfang:** drei Katalogeinträge, eine kleine Korrektur im Programm, Tests, Handbuch. Keine Migration, kein neues
Recht (`legal.edit` überall, wie heute), keine neue Oberfläche und daher auch kein neues Widget.

## 1. Was amtlich gilt (alles abgerufen am 28.12.2026)

| Aussage | Fundstelle |
|---|---|
| Die Verordnung gilt ab **20.01.2027**; einzelne Teile schon früher (u. a. Art. 26–42 ab 20.01.2024) | VO (EU) 2023/1230 Art. 54 [1] |
| Die Richtlinie 2006/42/EG wird zum 20.01.2027 aufgehoben. Verweise auf sie gelten als Verweise auf die Verordnung, zu lesen nach der Tabelle in Anhang XII | Art. 51 Abs. 2 [1] |
| Maschinen, die nach der Richtlinie **vor dem 20.01.2027 in Verkehr gebracht** wurden, dürfen weiter bereitgestellt werden. Für das Marktaufsichtsverfahren gilt bei ihnen schon Kapitel VI der Verordnung | Art. 52 Abs. 1 [1] |
| Alte EG-Baumusterprüfbescheinigungen bleiben bis zu ihrem Ablauf gültig | Art. 52 Abs. 2 [1] |
| Wer eine Maschine **wesentlich verändert**, gilt dafür als Hersteller | Art. 3 Nr. 16, Art. 18 [1] |
| Deutschland: Unterlagen auf Deutsch (§ 2), Bußgeld und Strafe (§§ 9, 10), Übergang für vor dem 20.01.2027 in Verkehr gebrachte Maschinen (§ 11); §§ 1, 2, 4 und 8–11 ab 20.01.2027 anzuwenden (§ 12) | MaschinenDG [3] |
| Die deutsche Maschinenverordnung (9. ProdSV) tritt mit Ablauf des 19.01.2027 außer Kraft (eingefügt durch dasselbe Gesetz wie das MaschinenDG) | 9. ProdSV § 10 [4] |

1. VO (EU) 2023/1230, konsolidierte Fassung **27.07.2026**, geändert durch VO (EU) 2024/2748 und VO (EU) 2026/1744:
   https://eur-lex.europa.eu/legal-content/DE/TXT/HTML/?uri=CELEX:02023R1230-20260727
2. Richtlinie 2006/42/EG, konsolidierte Fassung **30.05.2026**:
   https://eur-lex.europa.eu/legal-content/DE/TXT/HTML/?uri=CELEX:02006L0042-20260530
3. Maschinenverordnung-Durchführungsgesetz v. 02.12.2025, BGBl. 2025 I Nr. 302; die Seite nennt keinen „Stand“:
   https://www.gesetze-im-internet.de/maschinendg/
4. 9. ProdSV, Stand: zuletzt geändert durch Art. 3 V v. 02.03.2026 I Nr. 54:
   https://www.gesetze-im-internet.de/gsgv_9/

**Falle beim Datum:** Die ursprüngliche Fassung im Amtsblatt (L 165 v. 29.06.2023) nennt den 14.01.2027. Erst die
Berichtigung ABl. L 169 v. 04.07.2023, S. 35 setzt den **20.01.2027**. Der Link führt deshalb auf die konsolidierte
Fassung. Sie dient nur zur Information, verbindlich ist das Amtsblatt; das steht auch im Eintrag.

**Weitere Änderungen (an EUR-Lex nachgesehen am 28.12.2026):**
- **COM(2025) 504** (Digitalisierung, Verfahren 2025/0134/COD) ist **beschlossen**: Rat 11.12.2026, unterzeichnet 16.12.2026.
  In den Tagesübersichten des Amtsblatts (Reihe L) vom 17. bis 28.12.2026 war sie nicht zu finden; Nummer und Tag des
  Inkrafttretens sind also noch offen. Gelesen ist der angenommene Text PE-CONS 52/26 (Art. 4, 7, 8, Anhang IV). Er lässt
  Art. 51, 52 und 54 **unverändert, der 20.01.2027 bleibt**. Für Maschinen gelten seine Änderungen (Konformitätserklärung digital
  abrufbar, digitale Kontaktdaten) fast alle erst 30 Monate nach Inkrafttreten; der Vorschlag hatte noch den 20.01.2027 vorgesehen.
  Verfahren: https://eur-lex.europa.eu/procedure/EN/2025_134 ·
  Text: https://eur-lex.europa.eu/legal-content/DE/TXT/PDF/?uri=consil:PE_52_2026_INIT
- **COM(2026) 1184** („European Product Act“, Verfahren 2026/0390/COD) ist nur ein **Vorschlag** der Kommission vom 10.12.2026; seither
  kein weiterer Schritt. Er würde im Wesentlichen vier Jahre nach Inkrafttreten gelten.
  Verfahren: https://eur-lex.europa.eu/procedure/EN/2026_390

## 2. Was mit vorhandenen Einträgen geschieht

Am Code geprüft (`legalOffer`, `legalDecide` in `internal/web/legal_updates.go`):

| Im Betrieb vorhanden | Verhalten |
|---|---|
| Kein Eintrag zu Maschinen (der mitgelieferte Katalog hatte bisher keinen) | Drei Vorschläge „neue Vorschrift“, einzeln übernehmen oder verwerfen |
| **Selbst angelegter** Eintrag zur Maschinenrichtlinie oder 9. ProdSV | Bleibt unverändert stehen. Das PDH erkennt ihn nicht (er hat keinen Katalogschlüssel) und bietet die Richtlinie zusätzlich an. Wer schon einen hat, verwirft den Vorschlag; er kommt dann nicht wieder |
| Prüfpflicht mit Freitext „Grundlage: Maschinenrichtlinie …“ | Unverändert; der Text ist nicht mit den Rechtsquellen verbunden. Fristen ändern sich nicht |
| Dokumente, Konformitätserklärungen, Anlagen | Nicht berührt |

**Entscheidung: nebeneinander, nicht „ersetzt durch“.** Der Katalog kennt `Replaces`. Damit stünde an der Richtlinie
„ersetzt durch …“, und die Erinnerung an ihre Prüfung endete. Für Altmaschinen bleibt sie aber die Fassung, nach der sie
in Verkehr gebracht wurden. Deshalb zwei gleichrangige Einträge; der Stichtag steht **im Titel**. Die Texte sind so
formuliert, dass sie vor und nach dem 20.01.2027 stimmen.

**9. ProdSV ohne eigenen Eintrag.** Sie wird beim Eintrag der Richtlinie genannt. Als eigener Eintrag würde sie
automatisch geprüft und liefe auf „nicht prüfbar“, sobald die Seite nach der Aufhebung verschwindet.

## 3. Die drei Einträge (`internal/web/legal_catalog.go`)

Vorsatz `bm-` wie bisher (`TestLegalCatalog`), Rev 1, `Replaces` leer, **eigenes Abrufdatum** statt der gemeinsamen
Konstante `legalRetrieved` (14.12.2026).

**`bm-masch-vo`** – von Hand, Kennzeichen G, Art „gesetz“, Link [1]
- Titel: „Maschinenverordnung (EU) 2023/1230 – Maschinen ab 20.01.2027“
- Fundstelle: „VO (EU) 2023/1230 Art. 54 (gilt ab 20.01.2027), Art. 52 (Übergang: vorher nach Richtlinie 2006/42/EG in Verkehr
  gebrachte Maschinen), Art. 3 Nr. 16 und Art. 18 (wer eine Maschine wesentlich verändert, gilt als Hersteller), Art. 10 Abs. 7
  (Betriebsanleitung, auch digital), Anhang III (Sicherheitsanforderungen). Konsolidierte Fassung zur Information;
  verbindlich ist das Amtsblatt. Eine weitere Änderung zur Digitalisierung (Verfahren 2025/0134/COD, unterzeichnet 16.12.2026)
  lässt den Geltungsbeginn unverändert.“
- Stand: „Konsolidierte Fassung 27.07.2026, zuletzt geändert durch VO (EU) 2026/1744“

**`bm-masch-rl`** – von Hand, G, „gesetz“, Link [2]
- Titel: „Maschinenrichtlinie 2006/42/EG – Maschinen bis 19.01.2027“
- Fundstelle: „Für Maschinen, die vor dem 20.01.2027 in Verkehr gebracht wurden. Aufgehoben zum 20.01.2027 durch VO (EU) 2023/1230
  Art. 51 Abs. 2; Übergang Art. 52. In Deutschland umgesetzt durch die 9. ProdSV (außer Kraft mit Ablauf des
  19.01.2027, dort § 10). Bei Umbauten an Altmaschinen Art. 18 der neuen Verordnung beachten.“
- Stand: „Konsolidierte Fassung 30.05.2026“

**`bm-masch-dg`** – automatisch, G, „gesetz“, Link [3]
- Titel: „MaschinenDG – Durchführungsgesetz zur Maschinenverordnung“
- Fundstelle: „MaschinenDG § 2 (Anleitung und Konformitätserklärung in deutscher Sprache), §§ 9–10 (Bußgeld, Strafe), § 11 (Übergang für
  vor dem 20.01.2027 in Verkehr gebrachte Maschinen), § 12 (im Wesentlichen ab 20.01.2027 anzuwenden)“
- Stand: „Ausfertigung 02.12.2025, BGBl. 2025 I Nr. 302“

## 4. Schritte

1. **Quellen erneut ansehen** (Bautag): Zeigt EUR-Lex eine neuere konsolidierte Fassung? Dann Art. 3, 10, 18, 51, 52, 54 erneut
   lesen, Link, Stand und Abrufdatum anpassen. Ist EUR-Lex nicht lesbar, das festhalten und nichts aus dem Gedächtnis ergänzen.
2. **Falschmeldung verhindern** (Test zuerst). Das MaschinenDG hat in der XML-Datei keine Standangabe; der Prüflauf
   bildet dann „ohne Standangabe (Inhalt …)“. `legalDecide` merkt sich beim Übernehmen aber den Katalogtext als gesehenen
   Stand. Der erste Abruf würde deshalb sofort „Änderung gefunden“ melden. Lösung: Feld `NoState bool` in
   `legalShipped`; ist es gesetzt, bleibt `seen_state` beim Übernehmen leer, und der erste Abruf merkt sich den Stand nur.
   Für alle anderen Einträge ändert sich nichts.
3. **Drei Einträge** aufnehmen; `legalLaw`/`legalRef` bleiben, Abrufdatum und `NoState` werden je Eintrag gesetzt.
4. **Tests:**
   - `TestLegalCatalog`: prüft heute gegen den 14.12.2026 und lehnte ein späteres Abrufdatum als „Zukunft“ ab. Prüftag ist
     jetzt der heutige Tag.
   - Neu: Die drei Schlüssel sind da, keiner hat `Replaces`, beide Titel nennen den Stichtag.
   - Integration: Eintrag mit `NoState` übernehmen, prüfen → kein Vorschlag; Inhalt ändern, prüfen → genau einer.
   - Integration: Betrieb mit selbst angelegter „Maschinenrichtlinie“ und Prüfpflicht mit dieser Grundlage → nach Abgleich
     und Übernahme aller drei sind beide unverändert, die Richtlinie steht nicht auf „ersetzt“. Verworfenes kommt nicht wieder.
5. **Texte:** Handbuch-Kapitel „Rechtsquellen“ (kurzer Abschnitt „Maschinen: alt und neu“ mit Stichtag, Umbau, eigene
   Einträge, Hinweis „keine Rechtsberatung“); Quellensammlung `../notes/2026-12-14-rechtsquellen-betriebsmittel.md`
   um die vier Quellen oben ergänzen; `CHANGELOG.md` unter „Neu“, nächste Korrekturversion; Punkt in `AGENTS.md`.
6. **Prüfen und einspielen:** `go vet`, `go test ./...`, Integrationstests, Zweitprüfung; Seite im neuen Rahmen in Fiori und
   Fluent, hell und dunkel, schmal ansehen (lange Fundstellen). Einspielen **vor dem 20.01.2027**; die Vorschläge
   erscheinen danach mit dem nächsten Abgleich von selbst.

## 5. Grenzen

- **EUR-Lex prüft das PDH nicht automatisch**, die beiden EU-Einträge sind „von Hand“ (Erinnerung nach 12 Monaten). Wegen der
  beschlossenen Änderung (oben) empfiehlt das Handbuch, den Abstand auf 3 Monate zu stellen. Eine neue Fassung
  liefert sonst ein PDH-Update mit erhöhter Rev als Vorschlag.
- **Aufhebungen erkennt die automatische Prüfung nicht:** Die Angabe „aufgehoben“ (Art `Aufh` in der XML-Datei) wird
  heute übergangen. Betrifft dieses Paket nicht, gehört ins Rechtskataster (Etappe 1).
- Die Verordnung richtet sich vor allem an Hersteller, Händler und wer wesentlich umbaut. Prüfpflichten im Betrieb
  stehen in der BetrSichV; dieser Eintrag ist schon im Katalog. Neue Prüfpflichten legt das Paket nicht an.
- Die Zuordnung „alt oder neu“ je Anlage (Tag des Inverkehrbringens) ist nicht enthalten.
