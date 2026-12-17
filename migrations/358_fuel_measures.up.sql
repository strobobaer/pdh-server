-- 358_fuel_measures.up.sql
-- Fuhrpark: Tanken. Mitgelieferte Messgrößen im Feldsatz „Fahrzeug“ (Modul infrastructure):
-- Kilometerstand (Zähler, km), Betriebsstunden (Zähler, h) und Tankmenge (Verbrauch, l).
-- Nur hinzufügend und wiederholbar: Gibt es den Feldsatz nicht, geschieht nichts; ein schon
-- vorhandenes Feld gleichen Namens bleibt unverändert, ebenso seine Messangaben.
-- Entwurf docs/superpowers/specs/2026-12-16-messwert-import-design.md (Fuhrpark).

DO $$
DECLARE sid uuid; fid uuid; r record;
BEGIN
    SELECT id INTO sid FROM field_sets
     WHERE module = 'infrastructure' AND active AND lower(name) = lower('Fahrzeug')
     ORDER BY sort_order, created_at LIMIT 1;
    IF sid IS NULL THEN
        RETURN;
    END IF;

    FOR r IN SELECT * FROM (VALUES
        ('Kilometerstand',  'km', 'counter',     2000::double precision, 70),
        ('Betriebsstunden', 'h',  'counter',     24::double precision,   80),
        ('Tankmenge',       'l',  'consumption', NULL::double precision, 90)
    ) AS t(name, unit, kind, rise, ord)
    LOOP
        SELECT id INTO fid FROM field_defs WHERE field_set_id = sid AND lower(name) = lower(r.name) ORDER BY active DESC, sort_order LIMIT 1;
        IF fid IS NULL THEN
            INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order)
            VALUES (pdh_uuid_v7(), sid, r.name, 'number', r.unit, r.ord) RETURNING id INTO fid;
            -- Messangaben nur für das neu angelegte Feld: ein Feld der Firma bleibt, wie es ist.
            INSERT INTO field_measures (field_id, kind, max_rise_per_day)
            VALUES (fid, r.kind, r.rise)
            ON CONFLICT (field_id) DO NOTHING;
        END IF;
    END LOOP;
END $$;
