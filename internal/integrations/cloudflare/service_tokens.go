package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Dienst-Token (Access Service Tokens): Zugänge für Geräte ohne Person. Das Geheimnis liefert Cloudflare nur beim Anlegen und
// Erneuern. Der API-Token braucht „Access: Service Tokens: Edit“ (Konto). Quellen: Plan 2026-12-31-warp-etappe2.md.

type ServiceToken struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	ClientID     string     `json:"client_id"`
	ClientSecret string     `json:"client_secret,omitempty"`
	Enabled      *bool      `json:"enabled,omitempty"`
	ExpiresAt    time.Time  `json:"expires_at,omitzero"`
	LeakedAt     *time.Time `json:"leak_reported_at,omitempty"`
}

// Off: bei Cloudflare von Hand abgeschaltet. Fehlt die Angabe, gilt er als an.
func (t ServiceToken) Off() bool { return t.Enabled != nil && !*t.Enabled }

// Leaked: Cloudflare meldet das Geheimnis als öffentlich geworden.
func (t ServiceToken) Leaked() bool { return t.LeakedAt != nil && !t.LeakedAt.IsZero() }

func tokenPath(account, id string) string {
	p := acc(account) + "/access/service_tokens"
	if id != "" {
		p += "/" + url.PathEscape(id)
	}
	return p
}

func (c *Client) ServiceTokens(ctx context.Context, account string) ([]ServiceToken, error) {
	return listOf[ServiceToken](ctx, c, tokenPath(account, ""))
}

func (c *Client) postToken(ctx context.Context, path string, body any, secret bool) (*ServiceToken, error) {
	var out ServiceToken
	if _, err := c.do(ctx, http.MethodPost, path, body, &out); err != nil {
		return nil, err
	}
	if out.ID == "" || secret && (out.ClientID == "" || out.ClientSecret == "") {
		return nil, errors.New("Cloudflare: unerwartete Antwort (Dienst-Token unvollständig)")
	}
	return &out, nil
}

func (c *Client) CreateServiceToken(ctx context.Context, account, name string, valid time.Duration) (*ServiceToken, error) {
	return c.postToken(ctx, tokenPath(account, ""), map[string]string{"name": name, "duration": strconv.Itoa(int(valid.Hours())) + "h"}, true)
}

// RefreshServiceToken verlängert um die ursprüngliche Laufzeit ab jetzt; Client-ID und Geheimnis bleiben.
func (c *Client) RefreshServiceToken(ctx context.Context, account, id string) (*ServiceToken, error) {
	return c.postToken(ctx, tokenPath(account, id)+"/refresh", nil, false)
}

// RotateServiceToken vergibt ein neues Geheimnis; das bisherige gilt bis old weiter.
func (c *Client) RotateServiceToken(ctx context.Context, account, id string, old time.Time) (*ServiceToken, error) {
	return c.postToken(ctx, tokenPath(account, id)+"/rotate", map[string]string{"previous_client_secret_expires_at": old.UTC().Format(time.RFC3339)}, true)
}

func (c *Client) DeleteServiceToken(ctx context.Context, account, id string) error {
	_, err := c.do(ctx, http.MethodDelete, tokenPath(account, id), nil, nil)
	return err
}

// ServiceTokenRule: Regel „genau dieser Dienst-Token“.
func ServiceTokenRule(id string) AccessRule {
	raw, _ := json.Marshal(map[string]string{"token_id": id})
	return AccessRule{"service_token": raw}
}

// ServiceTokenOf liest die Kennung des Dienst-Tokens einer Regel ("" = andere Art).
func (r AccessRule) ServiceTokenOf() string {
	var v struct {
		ID string `json:"token_id"`
	}
	if raw, ok := r["service_token"]; !ok || json.Unmarshal(raw, &v) != nil {
		return ""
	}
	return v.ID
}
