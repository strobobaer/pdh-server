# Entwurf: Grafana-Dashboard als Folie im Bildschirmschoner

Stand 08.12.2026 · Arbeitsordner `D:/pdh-schoner`, Grundlage Branch `feature/bildschirmschoner` (Weg 1, vor dem Merge).
Status: **Entwurf, kein Code.** Baut erst nach dem Merge von Weg 1; Version beim Bau gegen `origin/main` neu vergeben
(Korrekturversion, keine Migration nötig, kein neues Recht).

## 1. Wunsch und Zweck

Anwender (08.12.2026): Im Bildschirmschoner sollen Grafana-Dashboards als Folie möglich sein, „Ja, gleich mit“ – noch vor
dem 12.12.2026. Zweck: Kennzahlen-Dashboards (Produktion, Energie) laufen in den Pausen auf Bürobildschirmen, ohne
dass jemand angemeldet ist.

## 2. Bestand (am Code geprüft)

- Die Folienart `grafana` gibt es bereits (`slideKindGrafana`, Formular `terminal_slide_form.gohtml`, Adressprüfung
  `parseGrafanaSlideURL`, Rahmen im Player `pdh-slides.js` mit `grafanaFrameUrl`, `frame-src` über `frameCSP`).
  Das Terminal zeigt sie über `/grafana/…` mit der **Sitzung des Terminal-Benutzers**; der Proxy
  (`grafana_proxy.go`, `GrafanaProxy`) verlangt `statistics.view` und meldet die Person per Auth-Proxy-Kopf an.
- Der Schoner lässt sie bewusst aus (`buildSlidesDoc`: `if v.Saver { continue }`; `saverReleaseCount` und die
  Freigabe-Route lehnen sie ab, Meldung „Grafana-Folien zeigt der Bildschirmschoner nicht“). Gründe: Der Schoner hat nur
  den Ausweis (`pdh_saver`, `Path=/schoner`), keine Sitzung, `/grafana/…` führte zur Anmeldung; und Grafana kennt keine
  Anlagen und Abteilungen – ein Viewer darf **alle** Datenquellen abfragen. Das verletzt „Darf nicht passieren 1“ aus
  dem Schoner-Entwurf.
- Das Statistik-Verzeichnis (`grafana_dashboards`, Auswahl-Vorschläge im Folienformular, `grafanaDiscover`) ist
  wiederverwendbar.

## 3. Ansätze und Abwägung

**A. Schoner-Proxy mit fester Rolle.** Neuer Weg `/schoner/grafana/*`, geprüft mit dem Ausweis, leitet an Grafana mit
einem festen Viewer-Konto weiter. Nachteil: Grafana-`/api/ds/query` ist für jedes Dashboard offen; Dashboard-Grenze nicht
durchsetzbar, Abteilungsgrenze unmöglich. Verworfen.

**B. Bild vom Grafana-Renderer.** PDH holt PNGs (`render/d-solo/…`) und zeigt sie wie Bildfolien. Sicher (kein Zugriff
vom Gerät), aber braucht das Zusatzpaket `grafana-image-renderer` (Speicher, Betrieb), nur Standbild je Minute, kein
Wert-Hover. Gut als spätere Ausbaustufe, jetzt zu schwer.

**C. Grafana „öffentliches Dashboard“ (empfohlen).** Grafana (ab 10, im PDH-Compose vorhanden) kann ein einzelnes
Dashboard über ein geheimes Zugriffs-Token ohne Anmeldung freigeben; Abfragen sind auf genau dieses Dashboard
beschränkt. Das PDH bietet am Schoner-Weg nur eine **Weißliste** an: `GET /schoner/grafana/public-dashboards/<token>`,
`/schoner/grafana/api/public/dashboards/<token>/…` und `/schoner/grafana/public/*` (Skripte, Schriften) – alles andere
404. Geprüft mit dem Schoner-Ausweis (nur von innen, nur wenn das Profil Grafana zeigen darf, nur wenn eine
freigegebene aktive Folie genau dieses Token führt), nur `GET`/`POST` auf die Abfrage-Pfade, ohne Anmelde-Köpfe und
Cookies. Eine Grenze bleibt: Das Dashboard zeigt, was seine Abfragen liefern – nicht nach Abteilungen getrennt; dafür
verantwortet die Person, die es in Grafana freigibt **und** im PDH für den Schoner freigibt (zwei bewusste Schritte).

## 4. Verhalten (Ansatz C)

- **Anlegen:** Im Folienformular der Art „Grafana-Dashboard“ ein Feld „Öffentlicher Link aus Grafana“ (Hinweis:
  Dashboard teilen → „Extern teilen“). Eingabe wird auf das Token zurückgeführt (`^[0-9a-f]{32}$`, Muster der Grafana-
  Tokens); gespeichert wird nur das Token in `terminal_slides.url` als `/schoner/grafana/public-dashboards/<token>`;
  die bisherige Grafana-Folie (Pfad `/grafana/d/…`) bleibt für Terminals unverändert. Eine Folie kann beides: Terminal nutzt
  weiter `url`, nur der Schoner das öffentliche Token (neues Feld `public_token`, **eine** kleine Migration nötig –
  siehe Abschnitt 9).
- **Dashboard/Panel:** Das ganze Dashboard; ein einzelnes Panel zeigt, wer in Grafana ein kleines Dashboard mit
  diesem Panel baut. **Zeitraum und Aktualisierung** stellt das Dashboard selbst ein (`?refresh=` wird vom PDH auf
  mindestens 30 s begrenzt angehängt, Vorgabe 1 min). Kiosk-Ansicht entfällt – die öffentliche Ansicht hat keine Menüs;
  Titel kommt aus dem Feld „Titel“ der Folie.
- **Ohne Benutzer:** Der Rahmen lädt vom Schoner-Ausweis (Cookie `pdh_saver`, gleicher Ursprung), nie mit einer Sitzung;
  der Proxy setzt keine Grafana-Anmeldung.
- **Grafana nicht erreichbar / Token ungültig:** Der Proxy antwortet 502/404; der Player erkennt das (Rahmen meldet
  kein Laden binnen 15 s) und **überspringt die Folie** bis zur nächsten Abfrage – bleibt keine Folie, zeigt der Schoner
  Uhr und Logo wie bisher. Keine Fehlertexte von Grafana auf dem Bildschirm.
- **Von außen oder nach Ablauf des Ausweises:** Folie fehlt (wie alle Datenfolien).
- **Aussehen:** Rahmen füllt die Bühne (`.g-frame`), keine eigenen Farben; Hell/Dunkel des Dashboards übernimmt das
  Dashboard (Parameter `theme=dark|light` aus dem Stil des Schoners). Fiori/Fluent betrifft nur den Rand/Titel, beide
  prüfen.

## 5. Rechte

- Folie freigeben: bestehendes `screensaver.release`, **zusätzlich** `statistics.view` überall (wer Grafana-Daten
  ansehen darf, darf sie auf einen Schoner stellen); beim Freigeben und Ändern am Server geprüft, nicht nur im Formular.
- Profil: Haken „Grafana-Folien zeigen“ (`system.ui_defaults`, Vorgabe aus), nur dann liefert der Schoner sie aus –
  die Abteilung des Profils begrenzt Grafana nicht, daher ausdrücklich je Profil.
- Der Schoner-Benutzer bekommt **kein** neues Recht (`statistics.view` ist nur überall vergebbar, nie für ihn).
- Kein neues Recht nötig; Handbuch „Administration“ nennt die Doppelbedingung. `### Sicherheit` im Änderungsprotokoll.

## 6. Handbuch und Texte (Anrede „du“)

Kapitel „Infobildschirm › Bildschirmschoner“: So geht's „Grafana-Dashboard auf den Schoner bringen“ (1 Dashboard in
Grafana extern teilen, 2 Folie anlegen und Link einfügen, 3 für den Schoner freigeben, 4 im Profil Grafana erlauben).
Warnkasten: „Wer den Link kennt, sieht das Dashboard ohne Anmeldung – teile nur Dashboards ohne vertrauliche Werte.“

## 7. Tests

Weißliste (nur drei Pfadmuster, `..`, Doppel-Kodierung, `//`, andere Methoden → 404/405); Ausweis nötig (ohne 401,
Sitzungstoken statt Ausweis → 401, von außen 403); Token muss zu einer aktiven, freigegebenen Folie des Profils
gehören; Profil ohne Haken zeigt keine; keine Anmelde-Köpfe/Cookies an Grafana; `saverReleaseCount` und
Freigabe-Route akzeptieren Grafana mit beiden Rechten; Doc-Test `buildSlidesDoc` (Terminal unverändert, Schoner mit
Haken zeigt, ohne nicht); Player-Skripttest (Überspringen bei Ladefehler); Browser: Grafana mit öffentlichem Dashboard,
beide Stile, hell/dunkel, 320–1366 px, Grafana gestoppt → Folie fehlt.

## 8. Aufwand

Etwa ein Arbeitstag mit Prüfung: Proxy-Weg und Weißliste, Formularfeld, Profil-Haken, Freigabe-Regeln, Player-Fallback,
Handbuch, Tests. Kein Zusatzdienst. Grafana-Version am Testverbund vorher prüfen (öffentliche Dashboards ab 10.x).

## 9. Offene Punkte

Nur eine Entscheidung gehört dem Anwender: **Ist ein „öffentliches Dashboard“ (Link ohne Anmeldung, auf genau dieses
Dashboard beschränkt, in Grafana von einer Person freigegeben) für den Schoner akzeptabel?** Wenn nein, bleibt nur B
(Bild über den Renderer, mehr Betrieb) oder die Folie entfällt. Technische Folge von C: kleine Migration für
`terminal_slides.public_token` und `screensaver_profiles.grafana_allowed` (alternativ ohne Migration: Token in `url` und
Haken in `app_settings`, ungeschickter).
