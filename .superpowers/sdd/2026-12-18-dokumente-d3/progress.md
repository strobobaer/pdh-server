# Dokumente D3: Firmenvorlagen und Vererbung (0.82.246)

Branch `feature/dokumente-d3` (lokal, nicht gepusht), Migration 399 `399_documents_inherit`, kein neues Recht.
Grundlage: Entwurf `docs/superpowers/specs/2026-12-17-formular-designer-design.md`, Abschnitt 8 und 16.3.

## Gebaut

- Modul `internal/modules/document`: `inherit.go` (Sperrliste, Overlay, `CheckLocked`, `Diff`, `Resolve`, `Compatible`),
  `inherit_store.go` (Ableiten, wirksame Definition, Veröffentlichen, Standard, Ausnahmen, Vorrang `EffectiveFor`,
  Basisänderung `flagDerived`/`Recheck`), `SaveDraft`/`Submit`/`release` prüfen die Sperren (einziger Schreibweg, gilt
  also auch für die Schnittstelle).
- Migration 399: `base_review`, Auslöser `documents_base_check` (Basis fest, nur Firma als Basis, gleiche Art,
  nur Abteilung/Person als Ableitung), Tabelle `document_exceptions`, eindeutige Standardvorlage je Abteilung/Person.
- Web: `documents_inherit.go` (Ableiten, Veröffentlichen, Standard, Ausnahmen, Prüfen, Benachrichtigungen),
  Karten in der Dokumentseite, Marken in der Liste (Verbindlich, Standard, Abgeleitet von, Basis geändert),
  Editor: Sperr-Haken je Objekt und Sperrliste (Firmenvorlage), ausgegraute Zeilen (Ableitung).
- Protokolle (`protoTemplate`) wählen die Vorlage über `EffectiveFor` (persönlich, Abteilung samt Oberabteilungen, Firma).

## Entscheidungen (konservativ, wo der Entwurf offen ließ)

1. Ableiten nur von einer Firmenvorlage mit freigegebener Revision, Tiefe 1 (Datenbank-Auslöser).
2. Sperren sind Teile (Format, Ausgabearten, Dokumentenkopf, Master, Seitenaufbau) plus Haken je Objekt im Inhalt.
   Der Pflichtteil des Dokumentenkopfs (Nummer, Revision, Stand, Freigeber) bleibt immer, auch bei voller Ausnahme.
3. „Abteilung darf abweichen“ (`allow_override`) hebt alle Sperren auf und erlaubt auch eigenständige Dokumente.
4. Eigenständige Dokumente (ohne Basis) neben einer **verbindlichen** Firmenvorlage gelten nur mit einer genehmigten
   Ausnahme `standalone`; sonst wird die Vorlage beim Vorrang übersprungen.
5. Ausnahmen: beantragen mit `forms.create` am Dokument, genehmigen/ablehnen/zurücknehmen nur `forms.admin` überall,
   1 bis 365 Tage, höchstens 3 offene Anträge je Dokument. Der Ablauf wirkt von selbst (Prüfung beim Rendern gegen
   `valid_until`), es gibt keinen Ablauf-Lauf und keine Erinnerung vor Ablauf.
6. Veröffentlichen (verbindlich, abweichen, Standard der Firma): `forms.admin` überall. Standard einer Abteilung:
   `forms.admin` in der Abteilung, einer Person: die Person selbst. Ableiten: `forms.create` in der Abteilung.
7. Basisänderung: bei jeder Freigabe einer Firmenvorlage prüft `flagDerived` alle Ableitungen mit freigegebener Revision.
   Unverträgliches steht auf „Basis geändert – bitte prüfen“, fällt auf die Firmenvorlage zurück, Verträgliches
   wird freigegeben. Meldung an Eigentümer und Abteilungsleitung (`departments.manager_id`).
8. Statt einer neuen Seite „Vorlagen“ erweitert D3 die Liste `/documents` (Spalte „Vorlage“ mit Verbindlich-Marke).
   Keine neue GET-Route, daher kein Eintrag in `pageTemplateDefs`.
9. Das Recht „Vorlagen veröffentlichen“ des Entwurfs 8.5 ist `forms.admin` überall; ein eigenes Recht wurde nicht angelegt.
10. Der Test `TestEnsureProtocolDocumentsTwice` überspringt Firmenvorlagen mit Namen „Firma …“ (Vererbungstests legen
    freigegebene Firmendokumente an, die sich nicht löschen lassen).

## Nicht gebaut / offen

- Ablauf-Erinnerung für Ausnahmen, Sammelansicht offener Ausnahmeanträge, Überschreiben der Sperren per Schnittstelle.
- Protokolle kennen heute nur das Firmendokument; Abteilungsvorlagen wirken, sobald jemand sie anlegt und zum Standard macht.
- Der Editor graut gesperrte Zeilen nur optisch aus; Änderungen daran verwirft der Server (`old[i]` bleibt).

## Nachbesserung nach unabhängiger Prüfung (18.12.2026)

Behoben (je mit Test): K1 Overlay bleibt in neuen Revisionen, Fingerabdruck und „in Prüfung“-Auslöser decken es ab (Migration 399, `revFingerprint`);
W1 Editor und neue Revision arbeiten auf der wirksamen Fassung (`docEditEffective`, `NewRevision`/`Submit` bilden `Resolve`+`Diff` neu);
W2 gesperrte Objekte behalten beim Speichern ihre Sperre (nur die Firmenvorlage setzt sie);
W3 persönliche Dokumente gehören der Person (`formsHas`, Gate-Abfragen über die Abteilung der Eigentümerin, `/default` am Handler geprüft);
W4 `Compatible` prüft zusätzlich `CheckLocked`, gesperrte Objekte stehen in `Resolve` an ihrer Stelle;
W5 `EffectiveFor` prüft Verträglichkeit und markiert sonst `base_review`; Ausnahme zurücknehmen und „abweichen“ ändern lösen die Nachprüfung aus;
W6 Pflichtkopf gilt auch für eigenständige Abteilungs-/persönliche Dokumente (`checkStandalone`);
W7 `protocols.document_base_revision` (Migration 399) hält die Basisrevision fest, der Auslöser `pdh_protocol_frozen` deckt sie ab.
Kleinigkeiten: Selbstgenehmigung mit Vermerk und Meldung, Verbindlichkeit nur für Firmendokumente und beim Standardwechsel zurückgesetzt, `colspan` 7.
Hinweis: Weil `Resolve` gesperrte Teile immer aus der Basis nimmt, ist eine Ableitung nach Ablauf einer Ausnahme meist weiter nutzbar (der Teil kommt aus der Firmenvorlage); zurückgefallen wird nur bei echter Unverträglichkeit.

Zurückgestellt (Prüfungspunkte 2, 4–11, 13, klein): nicht einzeln behoben; sie betreffen Randfälle ohne Rechtewirkung (Texte nur deutsch, Benachrichtigungstexte, Hinweise in Listen) und stehen hier zur Nachverfolgung.
## Zweite Nachprüfung (18.12.2026)
Behoben: (1) Resolve/mergeBody nehmen bei der Ausnahme „Objekte“ fehlende gesperrte Basisobjekte dazu, CheckLocked verlangt sie als Untergrenze (ändern ja, entfernen nein);
(2) formsHas: Formular-Administratoren überall dürfen persönliche Dokumente sehen, verwalten und (mit Freigaberecht überall) freigeben; die Eigentümerin allein nicht (Vier-Augen);
(3) Gate: persönliche Dokumente binden nicht an eine Abteilung (keine Zeile in den docRef-Abfragen), den Rest prüft formsHas – Webtest läuft über `permissionGate`, Eigentümerin ohne Stammabteilung;
(4) OverlayPage.Locked hält die gesperrten Objekte der Basis fest; mergeBody löst Dopplungen zugunsten der Basis auf, hält entsperrte Basisobjekte, `lockDrift` meldet Abweichungen („bitte prüfen“);
(5) checkStandalone in Submit, release, SetDefault; EffectiveFor erzwingt den Pflichtkopf bei alten Revisionen (`mandatoryBase`, `enforceMandatory`).
Klein: DecideException wertet Recheck neu (Flag wird zurückgesetzt, wenn wieder verträglich); Overlay.Empty ignoriert leere Listen; Editor sendet `basrev` und lehnt bei geänderter Basis mit „Bitte neu laden“ ab; persönliche Ableitungen erscheinen in der Liste der Firmenvorlage nur für Berechtigte.
Basis-Revision im Dokumentstempel: nicht im PDF-Layout, sondern begründet – `protocols.document_base_revision` (Migration 399) hält sie als Nachweis fest, der Kopf der Protokolle bleibt unverändert (kein Layoutbruch).
Bekannt: Ändert die Basis irgendein gesperrtes Objekt (auch nur den Text), steht jede Ableitung mit eigenen Seiten auf „bitte prüfen“, bis eine neue Revision freigegeben ist (bewusst streng).
## Dritte Nachprüfung (18.12.2026)
Behoben: W1 `otherReleaser` zählt bei persönlichen Dokumenten nur Formular-Administratoren mit Freigaberecht überall (Meldung nennt den Formular-Administrator); K1 `EffectiveFor` löst mit der einmal gelesenen Basis auf (kein zweites `baseFor`); K4 Handbuch berichtigt (Administratoren sehen, löschen, geben zurück und frei, bearbeiten nicht).
Nur Ledger: K3 beim Rückfall durch Abwahl „Abteilung darf abweichen“ oder Ablauf einer Ausnahme werden die Verantwortlichen nicht eigens benachrichtigt – das Modul `document` hat keinen Meldeweg, der Web-Handler nur bei neuer Basisrevision (`notifyBaseChanged`); „Basis geändert“ steht aber an der Ableitung und in der Liste. K2, K5–K7 (kleine Randpunkte der Prüfung) bleiben unverändert.