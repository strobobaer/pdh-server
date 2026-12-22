package messenger

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCodeRoundTrip(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		c, err := NewCode()
		if err != nil || len(c) != 8 || strings.ContainsAny(c, "01IO") {
			t.Fatalf("Code %q: %v", c, err)
		}
		if seen[c] {
			t.Fatal("doppelter Code")
		}
		seen[c] = true
		n, ok := NormalizeCode(" " + strings.ToLower(FormatCode(c)) + " ")
		if !ok || n != c {
			t.Fatalf("Normalisieren %q -> %q", c, n)
		}
	}
	for _, bad := range []string{"", "ABC", "ABCD-EFG0", "ABCDEFGHJ", "ÄBCDEFGH"} {
		if _, ok := NormalizeCode(bad); ok {
			t.Errorf("%q gilt als Code", bad)
		}
	}
	if CodeHash("ABCDEFGH") == CodeHash("ABCDEFGJ") || len(CodeHash("A")) != 64 {
		t.Error("Hash")
	}
	if AddrHash([]byte("a"), "telegram", "1") == AddrHash([]byte("b"), "telegram", "1") {
		t.Error("Adress-Hash ohne Schlüssel")
	}
}

func TestCommand(t *testing.T) {
	for in, want := range map[string][2]string{
		"/start ABCD-EFGH":    {"start", "ABCD-EFGH"},
		"/Start@MeinBot  X Y": {"start", "X Y"},
		"/stopp":              {"stopp", ""},
		"hallo /start":        {"", ""},
		"":                    {"", ""},
	} {
		c, a := Command(in)
		if c != want[0] || a != want[1] {
			t.Errorf("%q: %q %q", in, c, a)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(3, time.Hour)
	now := time.Now()
	for i := 0; i < 3; i++ {
		if l.Blocked("a", now) {
			t.Fatal("zu früh gesperrt")
		}
		l.Fail("a", now)
	}
	if !l.Blocked("a", now) || l.Blocked("b", now) {
		t.Fatal("Sperre je Schlüssel")
	}
	if l.Blocked("a", now.Add(2*time.Hour)) {
		t.Fatal("Sperre endet nicht")
	}
}

func TestNoticeNeverHasTitleUnlessAsked(t *testing.T) {
	for _, lang := range []string{"de", "en", "ro", "tr", "mk", "xx"} {
		for _, ev := range EventKinds {
			s := Notice(lang, ev, "fault", "https://pdh/faults/1", "")
			if s == "" || !strings.Contains(s, "https://pdh/faults/1") || strings.Contains(s, "{") || len(s) > 300 {
				t.Errorf("%s/%s: %q", lang, ev, s)
			}
		}
	}
	with := Notice("de", EventAssigned, "ticket", "L", "Pumpe\nkaputt")
	if !strings.Contains(with, "„Pumpe kaputt“") {
		t.Errorf("Titel: %q", with)
	}
	if long := Notice("de", EventDue, "task", "L", strings.Repeat("ä", 500)); len([]rune(long)) > 300 {
		t.Error("zu lang")
	}
}

func tgServer(t *testing.T, h func(method string, body map[string]any) (int, any)) (*Telegram, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/bot123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA/") {
			http.Error(w, "x", 404)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		code, resp := h(strings.TrimPrefix(r.URL.Path, "/bot123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA/"), body)
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return &Telegram{Token: "123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", Base: srv.URL, HTTP: srv.Client()}, srv
}

func TestTelegramCalls(t *testing.T) {
	tg, _ := tgServer(t, func(m string, b map[string]any) (int, any) {
		switch m {
		case "getMe":
			return 200, map[string]any{"ok": true, "result": map[string]any{"id": 42, "username": "pdh_bot"}}
		case "sendMessage":
			if b["chat_id"] == "403" {
				return 403, map[string]any{"ok": false, "error_code": 403, "description": "Forbidden: bot was blocked by the user"}
			}
			if b["chat_id"] == "429" {
				return 429, map[string]any{"ok": false, "error_code": 429, "description": "Too Many Requests", "parameters": map[string]any{"retry_after": 7}}
			}
			if o, _ := b["link_preview_options"].(map[string]any); o["is_disabled"] != true {
				t.Error("Linkvorschau nicht abgeschaltet")
			}
			return 200, map[string]any{"ok": true, "result": map[string]any{"message_id": 9}}
		case "getUpdates":
			return 200, map[string]any{"ok": true, "result": []any{
				map[string]any{"update_id": 5, "message": map[string]any{"text": "/start X", "chat": map[string]any{"id": 77, "type": "private"}, "from": map[string]any{"is_bot": false}}},
				map[string]any{"update_id": 6, "message": map[string]any{"text": "hi", "chat": map[string]any{"id": -5, "type": "group"}}},
				map[string]any{"update_id": 7},
			}}
		}
		return 404, map[string]any{"ok": false}
	})
	ctx := context.Background()
	if me, err := tg.Me(ctx); err != nil || me.Username != "pdh_bot" || me.ID != 42 {
		t.Fatalf("Me: %+v %v", me, err)
	}
	if id, err := tg.Send(ctx, "1", "x"); err != nil || id != "9" {
		t.Fatalf("Send: %q %v", id, err)
	}
	_, err := tg.Send(ctx, "403", "x")
	if se, ok := err.(*SendError); !ok || !se.Permanent {
		t.Fatalf("403 muss dauerhaft sein: %v", err)
	}
	_, err = tg.Send(ctx, "429", "x")
	if se, ok := err.(*SendError); !ok || se.Permanent || se.RetryAfter != 7*time.Second {
		t.Fatalf("429: %v", err)
	}
	ups, err := tg.Updates(ctx, 5, 0)
	if err != nil || len(ups) != 3 || !ups[0].Private || ups[0].Chat != "77" || ups[1].Private || ups[2].Text != "" {
		t.Fatalf("Updates: %+v %v", ups, err)
	}
}

func TestTelegramErrorsNeverLeakToken(t *testing.T) {
	tg := &Telegram{Token: "123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", Base: "http://127.0.0.1:1", HTTP: &http.Client{Timeout: time.Second}}
	_, err := tg.Me(context.Background())
	if err == nil || strings.Contains(err.Error(), "AAAA") || strings.Contains(err.Error(), "123456") {
		t.Fatalf("Fehlertext verrät den Token: %v", err)
	}
	tg2, _ := tgServer(t, func(string, map[string]any) (int, any) {
		return 401, map[string]any{"ok": false, "error_code": 401, "description": "Unauthorized 123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}
	})
	if _, err := tg2.Me(context.Background()); err == nil || strings.Contains(err.Error(), "AAAA") {
		t.Fatalf("Antworttext verrät den Token: %v", err)
	}
}

func TestValidTelegramToken(t *testing.T) {
	if !ValidTelegramToken("123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw") || ValidTelegramToken("abc") || ValidTelegramToken("1:2") || ValidTelegramToken("123456:AA /x") {
		t.Error("Tokenform")
	}
}
