# Produktionszeit 1a Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:executing-plans. Steps use checkbox syntax.

**Goal:** Feiertage, Betriebsruhe und eine änderbare Vorgabe gelten in der Stillstandsauswertung; Ausnahmen lassen sich kopieren.

**Architecture:** `workPlan` bleibt die eine Regel; freie Tage und Vorgabe werden beim Auswerten dazugegeben
(`withCalendar`). Die Kalendertabelle für Grafana kommt erst in Paket 2. Zeitkonto/Anwesenheit bleibt unverändert.

**Spec:** docs/superpowers/specs/2026-12-24-produktionszeit-design.md

## Global Constraints
- Vorgabe: Mo–Fr 07:00–14:30, Pause 12:00–12:30, änderbar; Recht `maintenance.admin` überall.
- Reihenfolge je Tag: Ausnahme → Feiertag/Betriebsruhe → Wochenzeiten → Vorgabe.
- Handbuch, CHANGELOG (0.82.395), beide Rahmen.

## Review Focus
- Nachtschicht vor einem Feiertag endet um Mitternacht.
- Anlage mit eigenen, aber leeren Wochenzeiten bleibt „nie Arbeit“ (keine Vorgabe).
- Kopieren auf ein Datum mit vorhandener Ausnahme ersetzt sie; Quelle selbst bleibt.
- Zeitraum beim Kopieren begrenzt (366 Tage, höchstens 400 Ausnahmen).
- Vorgabe ohne Pause ist gültig; Pause außerhalb der Zeit wird abgelehnt.

### Task 1: Regel
- [ ] Test `internal/web/production_time_test.go`; `workPlan.withCalendar(free map[string]string, def prodDefault) *workPlan`,
  `parseProdDefault(start, end, bs, be string) (prodDefault, error)`, `builtinProdDefault`.
- [ ] Stillstandsauswertung nutzt `withCalendar`; Hinweistext „Vorgabe“.

### Task 2: Vorgabe einstellen
- [ ] `app_settings` `production_default` = `07:00|14:30|12:00|12:30`; POST `/maintenance/production-default`
  (Regel in `gateRules`), Karte auf Instandhaltung → Regeln.

### Task 3: Ausnahmen kopieren
- [ ] Aktion `exc_copy` (`exception_id`, `from`, optional `until`, `weekday`), Formular je Ausnahme.
