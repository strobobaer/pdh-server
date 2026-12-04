package inventory

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Einmal-Kennung beim Reservieren am Vorgang (0.82.106): Kommt die Antwort zu spät, schickt die Auswahl
// (pdh-material.js) beim nächsten Klick mit unveränderter Auswahl dieselbe Kennung (Kopfzeile X-PDH-Once).
// Sie steht in der Transaktion der Buchung in request_once (Migration 122, für beide Server): Eine
// gleichzeitige zweite Anfrage wartet auf die erste und bekommt deren Reservierung; scheitert die erste,
// bucht die zweite. Ist die Reservierung inzwischen entfernt oder verbraucht, bucht die Kennung neu. Gezählt wird je Person, Vorgang, Teil, Lagerort und Menge.

type onceKey struct{}

const onceMaxLen = 100

// OnceContext: Kontext der Anfrage mit ihrer Einmal-Kennung für Reserve (ohne Kopfzeile unverändert).
func OnceContext(r *http.Request) context.Context {
	k := strings.TrimSpace(r.Header.Get("X-PDH-Once"))
	if k == "" || len(k) > onceMaxLen {
		return r.Context()
	}
	return context.WithValue(r.Context(), onceKey{}, k)
}

// reserveOnce trägt die Kennung ein. done: damit ist schon reserviert, id ist diese Reservierung. Sonst
// nach dem Reservieren keep(id) rufen. Ohne Kennung im Kontext geschieht nichts.
func reserveOnce(ctx context.Context, tx pgx.Tx, in *ReserveInput, userID string) (id string, done bool, keep func(id string) error, err error) {
	keep = func(string) error { return nil }
	once, _ := ctx.Value(onceKey{}).(string)
	if once == "" || uuid.Validate(userID) != nil {
		return "", false, keep, nil
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{"reserve", userID, in.Kind, normID(in.RefID), in.PartID, in.StorageNodeID, fmtQty(in.Qty), once}, "\x00")))
	token := uuid.UUID(sum[:16]).String()
	tag, err := tx.Exec(ctx, `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, 'reserve') ON CONFLICT (token) DO NOTHING`, token, userID)
	if err != nil {
		return "", false, keep, err
	}
	if tag.RowsAffected() == 0 {
		k, err := kindOf(in.Kind)
		if err != nil {
			return "", false, keep, err
		}
		// Sperre: Ist die Reservierung weg, bucht nur eine von mehreren gleichzeitigen Anfragen neu
		if err := tx.QueryRow(ctx, `SELECT replace(path, 'reserve:', '') FROM request_once WHERE token = $1::uuid FOR UPDATE`, token).Scan(&id); err != nil {
			return "", false, keep, err
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+k.table+` WHERE id::text = $1)`, id).Scan(&done); err != nil {
			return "", false, keep, err
		}
		if done {
			return id, true, keep, nil
		}
	}
	return "", false, func(id string) error {
		_, err := tx.Exec(ctx, `UPDATE request_once SET path = 'reserve:' || $2::text WHERE token = $1::uuid`, token, id)
		return err
	}, nil
}
