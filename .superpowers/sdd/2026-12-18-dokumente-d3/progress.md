# Dokumente D3: Firmenvorlagen und Vererbung (0.82.245)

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
