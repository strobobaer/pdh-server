-- 267_asset_links_qty_optional.up.sql
-- Betriebsmittel: Die verbaute Stückzahl am Ersatzteil ist freiwillig. Bei „braucht Teil“
-- (uses_part) darf die Menge jetzt fehlen (NULL); steht sie da, bleibt sie größer 0.
-- Bei allen anderen Rollen bleibt die Menge leer.

ALTER TABLE asset_links DROP CONSTRAINT IF EXISTS asset_links_qty;
ALTER TABLE asset_links ADD CONSTRAINT asset_links_qty CHECK (
    (role = 'uses_part' AND (qty IS NULL OR qty > 0))
    OR (role <> 'uses_part' AND qty IS NULL));
