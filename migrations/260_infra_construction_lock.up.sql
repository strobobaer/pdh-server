-- Projektmodus B1 (Korrektur Aufgabe 10, W1): Anlagen im Bau nur nacheinander kennzeichnen oder umhängen.
-- Der Auslöser pdh_infra_construction_check liest unter READ COMMITTED nur festgeschriebene Zeilen;
-- zwei gleichzeitige Transaktionen (Halle und Linie darunter, oder Verschieben gegen Einschalten)
-- sähen einander nicht und könnten einen verschachtelten Bau erzeugen. Deshalb nimmt der Auslöser
-- vor den Prüfungen eine Sperre (bis zum Ende der Transaktion); die Prüfungen laufen danach mit
-- frischem Stand. Die Go-Wege nehmen dieselbe Sperre schon am Anfang ihrer Transaktion
-- (lockConstruction), damit die Reihenfolge Sperre vor Zeilen überall gleich ist.
CREATE OR REPLACE FUNCTION pdh_infra_construction_check() RETURNS trigger AS $$
DECLARE
    marked_here boolean;
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.construction_project_id IS NOT NULL THEN
            PERFORM pg_advisory_xact_lock(hashtext('pdh_infra_construction'));
        END IF;
    ELSIF NEW.construction_project_id IS DISTINCT FROM OLD.construction_project_id
       OR NEW.parent_id IS DISTINCT FROM OLD.parent_id THEN
        PERFORM pg_advisory_xact_lock(hashtext('pdh_infra_construction'));
    END IF;
    -- Gibt es im Teilbaum unter dieser Anlage ein Kennzeichen?
    marked_here := EXISTS (
        WITH RECURSIVE sub AS (
            SELECT c.id, c.construction_project_id, 1 AS depth FROM infrastructure c WHERE c.parent_id = NEW.id
            UNION ALL
            SELECT c.id, c.construction_project_id, s.depth + 1
              FROM sub s JOIN infrastructure c ON c.parent_id = s.id WHERE s.depth < 50
        )
        SELECT 1 FROM sub WHERE construction_project_id IS NOT NULL
    );
    -- Mit eigenem Kennzeichen darf darunter keines sein
    IF NEW.construction_project_id IS NOT NULL AND marked_here THEN
        RAISE EXCEPTION 'Anlage im Bau: Darüber oder darunter ist schon eine Anlage im Bau.';
    END IF;
    -- Mit eigenem Kennzeichen oder Kennzeichen darunter darf darüber keines sein
    IF (NEW.construction_project_id IS NOT NULL OR marked_here) AND NEW.parent_id IS NOT NULL THEN
        IF EXISTS (
            WITH RECURSIVE up AS (
                SELECT a.id, a.construction_project_id, a.parent_id, 1 AS depth FROM infrastructure a WHERE a.id = NEW.parent_id
                UNION ALL
                SELECT a.id, a.construction_project_id, a.parent_id, u.depth + 1
                  FROM up u JOIN infrastructure a ON a.id = u.parent_id WHERE u.depth < 50
            )
            SELECT 1 FROM up WHERE construction_project_id IS NOT NULL
        ) THEN
            RAISE EXCEPTION 'Anlage im Bau: Darüber oder darunter ist schon eine Anlage im Bau.';
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
