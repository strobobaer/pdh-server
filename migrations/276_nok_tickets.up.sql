-- nOK-Meldungen der Anlagen-Schnellübersicht: welches Ticket zu welcher Anlage bzw. welchem
-- Bauteil gehört (kind = '' und position = 0: Meldung an der Anlage selbst).
CREATE TABLE IF NOT EXISTS infra_nok_tickets (
    ticket_id         UUID PRIMARY KEY REFERENCES tickets(id) ON DELETE CASCADE,
    infrastructure_id UUID NOT NULL REFERENCES infrastructure(id) ON DELETE CASCADE,
    kind              VARCHAR(40) NOT NULL DEFAULT '',
    position          INT NOT NULL DEFAULT 0,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_infra_nok_tickets_place ON infra_nok_tickets (infrastructure_id, kind, position);
