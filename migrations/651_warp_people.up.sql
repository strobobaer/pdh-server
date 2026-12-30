-- Zugang für Cloudflare-Geräte: zugelassene Personen. Gemerkt wird die E-Mail-Adresse beim Zulassen; ändert sie sich am Konto,
-- zählt die Person nicht mehr, bis sie neu zugelassen wird (warp.go, warpPeople). Wiederholbar.
CREATE TABLE IF NOT EXISTS warp_people (
    user_id  UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    email    TEXT NOT NULL CHECK (email = LOWER(email) AND email LIKE '%_@_%'),
    added_by UUID REFERENCES users(id) ON DELETE SET NULL,
    added_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS warp_people_added_by ON warp_people (added_by);
