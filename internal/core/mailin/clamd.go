package mailin

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// ErrScanUnavailable: der Virenscanner war nicht erreichbar oder antwortete unbrauchbar. Der Anhang bleibt dann
// gesperrt (nie „sauber“ raten).
var ErrScanUnavailable = errors.New("Virenscanner nicht erreichbar")

// ScanClamd schickt die Daten per INSTREAM an einen clamd. addr: "host:port" (TCP) oder "unix:/pfad". Ergebnis:
// infected mit dem Namen der Erkennung; ein Fehler heißt „nicht geprüft“.
func ScanClamd(ctx context.Context, addr string, r io.Reader, maxBytes int64) (infected bool, signature string, err error) {
	network, address := "tcp", strings.TrimSpace(addr)
	if strings.HasPrefix(address, "unix:") {
		network, address = "unix", strings.TrimPrefix(address, "unix:")
	}
	if address == "" {
		return false, "", ErrScanUnavailable
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, network, address)
	if err != nil {
		return false, "", fmt.Errorf("%w: %v", ErrScanUnavailable, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	if _, err := conn.Write([]byte("zINSTREAM\x00")); err != nil {
		return false, "", fmt.Errorf("%w: %v", ErrScanUnavailable, err)
	}
	buf := make([]byte, 32*1024)
	var sent int64
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			sent += int64(n)
			if maxBytes > 0 && sent > maxBytes {
				return false, "", errors.New("Anhang zu groß für die Prüfung")
			}
			var hdr [4]byte
			binary.BigEndian.PutUint32(hdr[:], uint32(n))
			if _, err := conn.Write(hdr[:]); err != nil {
				return false, "", fmt.Errorf("%w: %v", ErrScanUnavailable, err)
			}
			if _, err := conn.Write(buf[:n]); err != nil {
				return false, "", fmt.Errorf("%w: %v", ErrScanUnavailable, err)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return false, "", rerr
		}
	}
	if _, err := conn.Write([]byte{0, 0, 0, 0}); err != nil {
		return false, "", fmt.Errorf("%w: %v", ErrScanUnavailable, err)
	}
	resp, err := io.ReadAll(io.LimitReader(conn, 4096))
	if err != nil && len(resp) == 0 {
		return false, "", fmt.Errorf("%w: %v", ErrScanUnavailable, err)
	}
	return ParseClamdReply(string(resp))
}

// ParseClamdReply: „stream: OK“, „stream: Eicar-Test-Signature FOUND“ oder „… ERROR“.
func ParseClamdReply(s string) (bool, string, error) {
	s = strings.TrimRight(strings.TrimSpace(strings.Trim(s, "\x00")), "\x00")
	switch {
	case strings.HasSuffix(s, "OK"):
		return false, "", nil
	case strings.HasSuffix(s, "FOUND"):
		sig := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "stream:"), "FOUND"))
		return true, sig, nil
	}
	return false, "", fmt.Errorf("%w: unerwartete Antwort", ErrScanUnavailable)
}
