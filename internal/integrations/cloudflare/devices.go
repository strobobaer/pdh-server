package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// Geräte mit der Cloudflare-App (früher WARP): Geräteprüfung, wiederverwendbare Regeln und eine Anwendung, die von Anfang an
// eine Regel hat. Dazu lesend, was für das ganze Konto gilt (Anmeldeverfahren, Geräteprofil, Gateway-Proxy, Plätze).

// PostureGateway: Art der Geräteprüfung, die nur Geräte der eigenen Organisation besteht. Die ähnliche Art „warp“ ließe auch die
// private App durch.
const PostureGateway = "gateway"

// PostureRule: eine Geräteprüfung des Kontos.
type PostureRule struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
}

func (c *Client) list(ctx context.Context, path string, add func(json.RawMessage) error) error {
	for page := 1; page <= 50; page++ {
		var raw json.RawMessage
		env, err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s?per_page=100&page=%d", path, page), nil, &raw)
		if err != nil {
			return err
		}
		if len(raw) > 0 {
			if err := add(raw); err != nil {
				return fmt.Errorf("Cloudflare: unerwartete Antwort (%v)", err)
			}
		}
		if page >= env.ResultInfo.TotalPages {
			return nil
		}
	}
	return errors.New("Cloudflare: zu viele Einträge")
}

func listOf[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	var all []T
	err := c.list(ctx, path, func(raw json.RawMessage) error {
		var part []T
		if err := json.Unmarshal(raw, &part); err != nil {
			return err
		}
		all = append(all, part...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return all, nil
}

func acc(account string) string { return "/accounts/" + url.PathEscape(account) }

func (c *Client) PostureRules(ctx context.Context, account string) ([]PostureRule, error) {
	return listOf[PostureRule](ctx, c, acc(account)+"/devices/posture")
}

func (c *Client) CreatePostureRule(ctx context.Context, account string, p PostureRule) (*PostureRule, error) {
	var out PostureRule
	p.ID = ""
	if _, err := c.do(ctx, http.MethodPost, acc(account)+"/devices/posture", p, &out); err != nil {
		return nil, err
	}
	if out.ID == "" {
		return nil, errors.New("Cloudflare: unerwartete Antwort (Geräteprüfung ohne Kennung)")
	}
	return &out, nil
}

func (c *Client) DeletePostureRule(ctx context.Context, account, id string) error {
	_, err := c.do(ctx, http.MethodDelete, acc(account)+"/devices/posture/"+url.PathEscape(id), nil, nil)
	return err
}

// PostureUse: Regel „diese Geräteprüfung muss bestanden sein“.
func PostureUse(id string) AccessRule {
	raw, _ := json.Marshal(map[string]string{"integration_uid": id})
	return AccessRule{"device_posture": raw}
}

// PostureOf liest die Kennung der Geräteprüfung einer Regel ("" = andere Art).
func (r AccessRule) PostureOf() string {
	var v struct {
		ID string `json:"integration_uid"`
	}
	if raw, ok := r["device_posture"]; !ok || json.Unmarshal(raw, &v) != nil {
		return ""
	}
	return v.ID
}

// ReusablePolicy: eine Regel, die für sich steht und an Anwendungen gehängt wird.
type ReusablePolicy struct {
	AccessPolicy
	AppCount int `json:"app_count,omitempty"` // nur gelesen
}

func (c *Client) ReusablePolicies(ctx context.Context, account string) ([]ReusablePolicy, error) {
	return listOf[ReusablePolicy](ctx, c, acc(account)+"/access/policies")
}

func (c *Client) CreateReusablePolicy(ctx context.Context, account string, p AccessPolicy) (*ReusablePolicy, error) {
	var out ReusablePolicy
	p.ID = ""
	if _, err := c.do(ctx, http.MethodPost, acc(account)+"/access/policies", p, &out); err != nil {
		return nil, err
	}
	if out.ID == "" {
		return nil, errors.New("Cloudflare: unerwartete Antwort (Regel ohne Kennung)")
	}
	return &out, nil
}

// UpdateReusablePolicy ersetzt die ganze Regel.
func (c *Client) UpdateReusablePolicy(ctx context.Context, account, id string, p AccessPolicy) error {
	p.ID = ""
	_, err := c.do(ctx, http.MethodPut, acc(account)+"/access/policies/"+url.PathEscape(id), p, nil)
	return err
}

func (c *Client) DeleteReusablePolicy(ctx context.Context, account, id string) error {
	_, err := c.do(ctx, http.MethodDelete, acc(account)+"/access/policies/"+url.PathEscape(id), nil, nil)
	return err
}

// CreateAccessAppWith legt eine Anwendung an, die von Anfang an die Regel policy hat und nur das Anmeldeverfahren idp anbietet
// (idp leer: nur Dienst-Token, es gibt kein Anmeldeverfahren zu wählen).
func (c *Client) CreateAccessAppWith(ctx context.Context, account string, app AccessApp, policy, idp string) (*AccessApp, error) {
	type link struct {
		ID         string `json:"id"`
		Precedence int    `json:"precedence"`
	}
	body := map[string]any{
		"name": app.Name, "domain": app.Domain, "type": app.Type, "session_duration": app.SessionDuration,
		"policies":             []link{{ID: policy, Precedence: 1}},
		"app_launcher_visible": false, "http_only_cookie_attribute": true,
	}
	if idp != "" {
		body["allowed_idps"], body["auto_redirect_to_identity"] = []string{idp}, true
	}
	var out AccessApp
	if _, err := c.do(ctx, http.MethodPost, acc(account)+"/access/apps", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DetachAccessApp nimmt einer eigenen Anwendung alle Regeln ab. Ohne Regel lässt Access niemanden herein; so bleibt sie als Sperre
// stehen, während ihre Regeln gelöscht werden (eine benutzte Regel soll laut Cloudflare vorher aus der Anwendung). Ein PUT ersetzt die
// ganze Anwendung, deshalb geht alles andere so zurück, wie es gelesen wurde.
func (c *Client) DetachAccessApp(ctx context.Context, account, id string) error {
	path := acc(account) + "/access/apps/" + url.PathEscape(id)
	var app map[string]json.RawMessage
	if _, err := c.do(ctx, http.MethodGet, path, nil, &app); err != nil {
		return err
	}
	if len(app) == 0 {
		return errors.New("Cloudflare: unerwartete Antwort (keine Anwendung)")
	}
	for _, k := range []string{"id", "aud", "created_at", "updated_at"} { // vergibt Cloudflare
		delete(app, k)
	}
	app["policies"] = json.RawMessage("[]")
	_, err := c.do(ctx, http.MethodPut, path, app, nil)
	return err
}

// IdentityProvider: ein Anmeldeverfahren der Organisation.
type IdentityProvider struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"` // onetimepin = Code per E-Mail
}

func (c *Client) IdentityProviders(ctx context.Context, account string) ([]IdentityProvider, error) {
	return listOf[IdentityProvider](ctx, c, acc(account)+"/access/identity_providers")
}

// DeviceProfile: das Standardprofil der Geräte (nur gelesen).
type DeviceProfile struct {
	Mode struct {
		Mode string `json:"mode"`
	} `json:"service_mode_v2"`
	Include []SplitEntry `json:"include"`
	Exclude []SplitEntry `json:"exclude"`
}

// SplitEntry: ein Eintrag der Liste, was über Cloudflare läuft (Include) oder nicht (Exclude).
type SplitEntry struct {
	Address string `json:"address"`
	Host    string `json:"host"`
}

func (c *Client) DeviceProfile(ctx context.Context, account string) (*DeviceProfile, error) {
	var p DeviceProfile
	_, err := c.do(ctx, http.MethodGet, acc(account)+"/devices/policy", nil, &p)
	return &p, err
}

// GatewayProxy: Läuft der Verkehr der Geräte durch Gateway (TCP)? Ohne das besteht kein Gerät die Prüfung.
func (c *Client) GatewayProxy(ctx context.Context, account string) (bool, error) {
	var p struct {
		TCP *bool `json:"gateway_proxy_enabled"`
	}
	if _, err := c.do(ctx, http.MethodGet, acc(account)+"/devices/settings", nil, &p); err != nil {
		return false, err
	}
	return p.TCP != nil && *p.TCP, nil
}

// SeatsUsed zählt die belegten Plätze der Organisation.
func (c *Client) SeatsUsed(ctx context.Context, account string) (int, error) {
	type user struct {
		Access  bool `json:"access_seat"`
		Gateway bool `json:"gateway_seat"`
	}
	us, err := listOf[user](ctx, c, acc(account)+"/access/users")
	n := 0
	for _, u := range us {
		if u.Access || u.Gateway {
			n++
		}
	}
	return n, err
}
