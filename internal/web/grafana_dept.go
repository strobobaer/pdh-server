package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/grafanadb"
)

// Statistik nur für die eigene Abteilung: Wer ohne Bearbeitungsrecht in Grafana ist, fragt nicht über „PDH Statistik“
// (alle Abteilungen), sondern über eine Datenquelle mit dem Datenbankbenutzer seiner Abteilung. Der Durchreicher
// ersetzt die Kennung; die Grenze selbst steht in den Sichten (Migration 458). Jeder Fehler heißt: keine Zahlen.

var errGrafanaNoDept = errors.New("Du bist keiner Abteilung zugeordnet – deshalb gibt es keine Zahlen")

// grafanaSetupUser: Anmeldung, mit der das PDH die Datenquellen in Grafana anlegt (nur über die interne Adresse).
const grafanaSetupUser = "pdh-statistik-einrichtung"

// grafanaDeptDone: zuletzt eingerichtete Abteilungen (spart nur die Einrichtung; welche Datenquelle jemand bekommt,
// wird bei jeder Anfrage neu aus der Datenbank gelesen).
var (
	grafanaDeptMu   sync.Mutex
	grafanaDeptDone = map[string]time.Time{}
)

const grafanaDeptRecheck = 5 * time.Minute

// grafanaDeptSource: Kennung der Datenquelle für die Abteilung der Person; legt Benutzer und Datenquelle bei Bedarf an.
func (h *Handler) grafanaDeptSource(ctx context.Context, userID string) (string, error) {
	var dept string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid AND active`, userID).Scan(&dept); err != nil {
		return "", err
	}
	if dept == "" {
		return "", errGrafanaNoDept
	}
	pw := os.Getenv("PDH_GRAFANA_DB_PASSWORD")
	if pw == "" {
		return "", errors.New("PDH_GRAFANA_DB_PASSWORD fehlt")
	}
	role := grafanadb.DeptRole(dept)
	uid := "pdh-stat-" + strings.TrimPrefix(role, "pdh_stat_d")
	grafanaDeptMu.Lock() // auch gegen gleichzeitige GRANTs
	defer grafanaDeptMu.Unlock()
	if time.Since(grafanaDeptDone[uid]) < grafanaDeptRecheck {
		return uid, nil
	}
	if _, err := grafanadb.EnsureDeptReader(ctx, h.db, dept, pw); err != nil {
		return "", err
	}
	if err := grafanaEnsureSource(ctx, uid, "PDH Statistik "+strings.TrimPrefix(uid, "pdh-stat-"), role, pw); err != nil {
		return "", err
	}
	grafanaDeptDone[uid] = time.Now()
	return uid, nil
}

// grafanaEnsureSource legt die Datenquelle nach dem Muster von „PDH Statistik“ an oder bringt sie auf Stand.
func grafanaEnsureSource(ctx context.Context, uid, name, role, password string) error {
	admin := func(method, path string, body []byte) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(grafanaInternalURL(), "/")+grafanaProxyPath+path, bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("X-WEBAUTH-USER", grafanaSetupUser)
		req.Header.Set("X-WEBAUTH-ROLE", "Admin")
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return resp.StatusCode, b, err
	}
	code, b, err := admin(http.MethodGet, "/api/datasources/uid/"+grafanaStatDS, nil)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("Datenquelle „PDH Statistik“ nicht lesbar (HTTP %d): %v", code, err)
	}
	var tpl struct {
		Type     string         `json:"type"`
		Access   string         `json:"access"`
		URL      string         `json:"url"`
		JSONData map[string]any `json:"jsonData"`
	}
	if err := json.Unmarshal(b, &tpl); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"name": name, "uid": uid,
		"type": tpl.Type, "access": tpl.Access, "url": tpl.URL, "user": role, "jsonData": tpl.JSONData,
		"secureJsonData": map[string]string{"password": password},
	})
	if err != nil {
		return err
	}
	method, path := http.MethodPost, "/api/datasources"
	if code, _, err = admin(http.MethodGet, "/api/datasources/uid/"+uid, nil); err != nil {
		return err
	} else if code == http.StatusOK {
		method, path = http.MethodPut, "/api/datasources/uid/"+uid
	}
	if code, b, err = admin(method, path, payload); err != nil || code != http.StatusOK {
		return fmt.Errorf("Datenquelle „%s“ nicht angelegt (HTTP %d): %v %.200s", name, code, err, b)
	}
	return nil
}

// grafanaRewriteDs ersetzt in einer Abfrage die Datenquelle „PDH Statistik“ durch uid. Alles andere bleibt.
func grafanaRewriteDs(body []byte, uid string) ([]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil, false
	}
	var walk func(x any, depth int)
	walk = func(x any, depth int) {
		if depth > 20 {
			return
		}
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if strings.EqualFold(k, "datasource") {
					switch d := val.(type) {
					case map[string]any:
						if d["uid"] == grafanaStatDS {
							d["uid"] = uid
						}
					case string:
						if d == grafanaStatDS {
							t[k] = uid
						}
					}
				}
				walk(t[k], depth+1)
			}
		case []any:
			for _, e := range t {
				walk(e, depth+1)
			}
		}
	}
	walk(v, 0)
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return nil, false
	}
	return out.Bytes(), true
}
