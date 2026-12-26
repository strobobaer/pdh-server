package syslog

import (
	"bufio"
	"errors"
	"io"
	"strconv"
)

// maxOctets: größere Längenangaben (TCP mit Zählung, RFC 6587) sind Unsinn – die Verbindung endet.
const maxOctets = 1 << 16

var errFrame = errors.New("unzulässige Längenangabe")

// readFrame liest eine Meldung aus dem TCP-Strom: mit Längenangabe („123 <…“) oder bis zum Zeilenende bzw.
// Nullbyte. Zu lange Meldungen werden auf MaxLine gekürzt, der Rest verworfen.
func readFrame(br *bufio.Reader) ([]byte, error) {
	for {
		if n := octetCount(br); n != 0 {
			if n > maxOctets {
				return nil, errFrame
			}
			buf := make([]byte, min(n, MaxLine))
			if _, err := io.ReadFull(br, buf); err != nil {
				return nil, err
			}
			if _, err := br.Discard(n - len(buf)); err != nil {
				return buf, err
			}
			return buf, nil
		}
		var buf []byte
		for {
			c, err := br.ReadByte()
			if err != nil {
				return buf, err
			}
			if c == '\n' || c == 0 {
				break
			}
			if len(buf) < MaxLine {
				buf = append(buf, c)
			}
		}
		for len(buf) > 0 && buf[len(buf)-1] == '\r' {
			buf = buf[:len(buf)-1]
		}
		if len(buf) > 0 {
			return buf, nil
		}
	}
}

// octetCount: steht „Zahl Leerzeichen <“ am Anfang, liefert es die Zahl und verbraucht „Zahl “; sonst 0.
// Es wird nie weiter vorausgelesen, als die bisherigen Zeichen dazu passen (sonst hinge eine kurze Zeile).
func octetCount(br *bufio.Reader) int {
	for i := 1; i <= 8; i++ {
		b, err := br.Peek(i)
		if err != nil {
			return 0
		}
		switch c := b[i-1]; {
		case c >= '0' && c <= '9' && (i > 1 || c != '0'):
			continue
		case c == ' ' && i > 1:
			next, err := br.Peek(i + 1)
			if err != nil || next[i] != '<' {
				return 0
			}
			n, _ := strconv.Atoi(string(next[:i-1]))
			_, _ = br.Discard(i)
			return n
		}
		return 0
	}
	return 0
}
