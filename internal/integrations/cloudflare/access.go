package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Cloudflare Access (Zero Trust): Anwendungen und ihre Richtlinien. Das PDH legt hier nur die
// Anwendung für den SSH-Namen an und prüft, ob sie wirklich schützt. Der API-Token braucht dafür
// „Access: Apps and Policies: Edit“ (Konto).

// AccessRule: eine Regel einer Richtlinie (Include/Exclude/Require). Die Schlüssel sind die von
// Cloudflare: email, email_domain, everyone, group, service_token, any_valid_service_token, ip …
type AccessRule map[string]json.RawMessage

// AccessPolicy: eine Richtlinie einer Anwendung.
type AccessPolicy struct {
	ID       string       `json:"id,omitempty"`
	Name     string       `json:"name"`
	Decision string       `json:"decision"` // allow | deny | bypass | non_identity
	Include  []AccessRule `json:"include"`
	Exclude  []AccessRule `json:"exclude,omitempty"`
	Require  []AccessRule `json:"require,omitempty"`
}

// AccessApp: eine Access-Anwendung.
type AccessApp struct {
	ID              string         `json:"id,omitempty"`
	Name            string         `json:"name"`
	Domain          string         `json:"domain"`
	Type            string         `json:"type"`
	SessionDuration string         `json:"session_duration,omitempty"`
	AUD             string         `json:"aud,omitempty"` // Audience-Kennung (nur gelesen)
	Policies        []AccessPolicy `json:"policies,omitempty"`
	// Weitere Namen, für die dieselbe Anwendung gilt (nur gelesen; das PDH setzt sie nie).
	SelfHostedDomains []string            `json:"self_hosted_domains,omitempty"`
	Destinations      []AccessDestination `json:"destinations,omitempty"`
}

// AccessDestination: ein weiteres Ziel einer Anwendung.
type AccessDestination struct {
	Type string `json:"type,omitempty"`
	URI  string `json:"uri,omitempty"`
}

// EmailRule: Regel „genau diese E-Mail-Adresse“.
func EmailRule(email string) AccessRule {
	raw, _ := json.Marshal(map[string]string{"email": email})
	return AccessRule{"email": raw}
}

// Kinds nennt die Arten der Regel („email“, „everyone“ …).
func (r AccessRule) Kinds() []string {
	var out []string
	for k := range r {
		out = append(out, k)
	}
	return out
}

// EmailOf liest die Adresse einer E-Mail-Regel.
func (r AccessRule) EmailOf() string {
	raw, ok := r["email"]
	if !ok {
		return ""
	}
	var v struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	return v.Email
}

// AccessApps liest alle Anwendungen des Kontos samt ihrer Richtlinien. Ohne die Berechtigung
// antwortet Cloudflare mit 403 (ErrAuth).
func (c *Client) AccessApps(ctx context.Context, account string) ([]AccessApp, error) {
	var all []AccessApp
	for page := 1; page <= 50; page++ {
		var apps []AccessApp
		env, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/accounts/%s/access/apps?per_page=100&page=%d", url.PathEscape(account), page), nil, &apps)
		if err != nil {
			return nil, err
		}
		all = append(all, apps...)
		if page >= env.ResultInfo.TotalPages {
			break
		}
	}
	return all, nil
}

// AccessAppPolicies liest die Richtlinien einer Anwendung (die Liste der Anwendungen enthält sie nicht
// in jedem Konto vollständig).
func (c *Client) AccessAppPolicies(ctx context.Context, account, app string) ([]AccessPolicy, error) {
	var all []AccessPolicy
	for page := 1; page <= 50; page++ {
		var ps []AccessPolicy
		env, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/accounts/%s/access/apps/%s/policies?per_page=100&page=%d", url.PathEscape(account), url.PathEscape(app), page), nil, &ps)
		if err != nil {
			return nil, err
		}
		all = append(all, ps...)
		if page >= env.ResultInfo.TotalPages {
			break
		}
	}
	return all, nil
}

// CreateAccessApp legt eine Anwendung an (ohne Richtlinie).
func (c *Client) CreateAccessApp(ctx context.Context, account string, app AccessApp) (*AccessApp, error) {
	var out AccessApp
	app.ID, app.Policies = "", nil
	if _, err := c.do(ctx, http.MethodPost, "/accounts/"+url.PathEscape(account)+"/access/apps", app, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateAccessPolicy legt eine Richtlinie an der Anwendung an.
func (c *Client) CreateAccessPolicy(ctx context.Context, account, app string, p AccessPolicy) (*AccessPolicy, error) {
	var out AccessPolicy
	p.ID = ""
	if _, err := c.do(ctx, http.MethodPost, "/accounts/"+url.PathEscape(account)+"/access/apps/"+url.PathEscape(app)+"/policies", p, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteAccessApp löscht eine Anwendung samt ihrer Richtlinien.
func (c *Client) DeleteAccessApp(ctx context.Context, account, app string) error {
	_, err := c.do(ctx, http.MethodDelete, "/accounts/"+url.PathEscape(account)+"/access/apps/"+url.PathEscape(app), nil, nil)
	return err
}

var accessTeamRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// AccessTeamName liest den Team-Namen der Zero-Trust-Organisation („<team>.cloudflareaccess.com“).
// Der Token braucht dafür „Access: Organizations, Identity Providers, and Groups Read“ (Konto).
// Eine andere Domain wird nicht geraten: cloudflared baut die Adresse selbst aus dem Team-Namen.
func (c *Client) AccessTeamName(ctx context.Context, account string) (string, error) {
	var org struct {
		AuthDomain string `json:"auth_domain"`
	}
	if _, err := c.do(ctx, http.MethodGet, "/accounts/"+url.PathEscape(account)+"/access/organizations", nil, &org); err != nil {
		return "", err
	}
	team, ok := strings.CutSuffix(strings.ToLower(strings.TrimSpace(org.AuthDomain)), ".cloudflareaccess.com")
	if !ok || !accessTeamRe.MatchString(team) {
		return "", errors.New("Cloudflare: unerwartete Antwort (kein Team-Name)")
	}
	return team, nil
}

// AccessCheck: cloudflared prüft vor dem Weiterleiten das Access-Token selbst (originRequest.access).
type AccessCheck struct {
	Required bool     `json:"required"`
	TeamName string   `json:"teamName"`
	AudTag   []string `json:"audTag"`
}

// AccessOrigin: originRequest mit dieser Prüfung. Ohne Team-Namen oder AUD gibt es keine (nil):
// eine halbe Angabe würde jede Verbindung abweisen oder die ganze Tunnel-Einstellung ungültig machen.
func AccessOrigin(team, aud string) json.RawMessage {
	if team == "" || aud == "" {
		return nil
	}
	raw, _ := json.Marshal(map[string]AccessCheck{"access": {Required: true, TeamName: team, AudTag: []string{aud}}})
	return raw
}

// Access liest die Prüfung einer Regel.
func (i Ingress) Access() AccessCheck {
	var o struct {
		Access AccessCheck `json:"access"`
	}
	_ = json.Unmarshal(i.OriginRequest, &o)
	return o.Access
}
