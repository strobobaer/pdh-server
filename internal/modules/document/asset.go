package document

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
)

// Bild-Assets (Tabelle doc_assets, Migration 439): Bilder gehören dem Dokument. Dieses Paket prüft Typ und Größe;
// das Recht an Dokument und Abteilung prüft der Handler (internal/web/design_assets.go).

// MaxAssetBytes: größtes Bild (nach der Verkleinerung im Browser).
const MaxAssetBytes = 10 << 20

// Fehler der Assets.
var (
	ErrAssetType  = errors.New("document: Bildtyp nicht erlaubt")
	ErrAssetSize  = errors.New("document: Bild zu groß oder leer")
	ErrAssetFound = errors.New("document: Bild nicht gefunden")
)

// Asset: ein gespeichertes Bild (ohne Inhalt, wenn nur die Angaben gelesen werden).
type Asset struct {
	ID, DocumentID, Name, Mime, SHA256 string
	Size                               int
	Data                               []byte
}

var assetTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// AssetMime prüft den Inhalt (nicht den Namen und nicht die Angabe des Browsers) und liefert den Typ.
func AssetMime(data []byte) (string, error) {
	if len(data) == 0 || len(data) > MaxAssetBytes {
		return "", ErrAssetSize
	}
	mt := http.DetectContentType(data)
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = mt[:i]
	}
	if !assetTypes[mt] {
		return "", ErrAssetType
	}
	return mt, nil
}

// SaveAsset legt das Bild an. Dasselbe Bild (gleiche Prüfsumme) im selben Dokument gibt es nur einmal.
func (s Store) SaveAsset(ctx context.Context, q Q, docID, name string, data []byte, userID string) (*Asset, error) {
	mt, err := AssetMime(data)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, name)
	if r := []rune(name); len(r) > 200 {
		name = string(r[:200])
	}
	a := &Asset{DocumentID: docID, Name: name, Mime: mt, SHA256: hexSum, Size: len(data)}
	err = q.QueryRow(ctx, `
		INSERT INTO doc_assets (document_id, name, mime, size_bytes, sha256, data, created_by)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (document_id, sha256) DO UPDATE SET name = doc_assets.name
		RETURNING id::text`, docID, name, mt, len(data), hexSum, data, nul(userID)).Scan(&a.ID)
	if err != nil {
		return nil, err
	}
	return a, nil
}

// GetAsset liest das Bild samt Inhalt.
func (s Store) GetAsset(ctx context.Context, q Q, id string) (*Asset, error) {
	if !ValidAssetID(id) {
		return nil, ErrAssetFound
	}
	a := &Asset{}
	err := q.QueryRow(ctx, `SELECT id::text, document_id::text, name, mime, size_bytes, sha256, data FROM doc_assets WHERE id = $1::uuid`, id).
		Scan(&a.ID, &a.DocumentID, &a.Name, &a.Mime, &a.Size, &a.SHA256, &a.Data)
	if err != nil {
		return nil, ErrAssetFound
	}
	return a, nil
}
