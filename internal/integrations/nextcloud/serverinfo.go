package nextcloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// ServerInfo: die Werte der App „serverinfo“, die die Serverauslastung zeigt. Zeiger/leer = nicht geliefert.
type ServerInfo struct {
	Version   string
	FreeSpace *int64 // Bytes im Datenordner
	Active5m  *int64
	Active1h  *int64
	Active24h *int64
}

// ErrNoServerInfo: die App „serverinfo“ ist nicht da.
var ErrNoServerInfo = errors.New("nextcloud: app serverinfo nicht vorhanden")

// flexInt: Nextcloud liefert Zahlen je nach Version als Zahl oder Zeichenkette.
type flexInt struct{ v *int64 }

func (f *flexInt) UnmarshalJSON(b []byte) error {
	if n, err := strconv.ParseFloat(strings.Trim(string(b), `"`), 64); err == nil && n >= 0 {
		i := int64(n)
		f.v = &i
	}
	return nil
}

// ServerInfo liest /ocs/v2.php/apps/serverinfo/api/v1/info (nur Administratoren), ohne App- und Update-Abfragen.
func (c *UserClient) ServerInfo(ctx context.Context) (ServerInfo, error) {
	var out ServerInfo
	if !c.Enabled() {
		return out, errors.New("Nextcloud ist nicht eingerichtet (Server-Einstellungen → Nextcloud)")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/ocs/v2.php/apps/serverinfo/api/v1/info?format=json&skipApps=true&skipUpdate=true", nil)
	if err != nil {
		return out, err
	}
	req.SetBasicAuth(c.username, c.password)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("OCS-APIRequest", "true")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return out, ErrLoginFailed
	case http.StatusNotFound:
		return out, ErrNoServerInfo
	default:
		return out, fmt.Errorf("nextcloud: %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return out, err
	}
	var r struct {
		OCS struct {
			Data struct {
				Nextcloud struct {
					System struct {
						Version   string  `json:"version"`
						FreeSpace flexInt `json:"freespace"`
					} `json:"system"`
				} `json:"nextcloud"`
				ActiveUsers struct {
					M5  flexInt `json:"last5minutes"`
					H1  flexInt `json:"last1hour"`
					H24 flexInt `json:"last24hours"`
				} `json:"activeUsers"`
			} `json:"data"`
		} `json:"ocs"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return out, errors.New("nextcloud: unerwartete Antwort")
	}
	d := r.OCS.Data
	out.Version, out.FreeSpace = d.Nextcloud.System.Version, d.Nextcloud.System.FreeSpace.v
	out.Active5m, out.Active1h, out.Active24h = d.ActiveUsers.M5.v, d.ActiveUsers.H1.v, d.ActiveUsers.H24.v
	if out.Version == "" && out.Active5m == nil {
		return out, errors.New("nextcloud: unerwartete Antwort")
	}
	return out, nil
}
