package mini

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
)

func TestMiniHTTP(t *testing.T) {
	const token = "fixture-bot-token"
	upstream := testutil.NewYard(t)
	var reads atomic.Int64
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		w.WriteHeader(500)
	}))
	defer local.Close()
	cfg := config.Config{Yard: "fixture-yard", Language: "ru", Bot: config.Bot{UserID: 4503599627370495},
		Yardr: config.Yardr{Socket: upstream.Socket},
		Mini:  config.Mini{Enabled: true, LocalReadURL: local.URL, MaxAgeSeconds: 3600}}
	s, err := New(&cfg, token, "fixture_bot")
	cfg.Mini.Enabled = false
	disabled, disabledErr := New(&cfg, token, "fixture_bot")
	if err != nil || disabledErr != nil {
		t.Fatal(err, disabledErr)
	}
	now := time.Now()
	const api = "/mini/api/bootstrap"
	const user = `{"id":4503599627370495,"future_field":true}`
	sign := func(age time.Duration, user, signature string) string {
		date := strconv.FormatInt(now.Add(age).Unix(), 10)
		check, query := "auth_date="+date, "user="+url.QueryEscape(user)+"&auth_date="+date
		if signature != "" {
			check += "\nsignature=" + signature
			query += "&signature=" + url.QueryEscape(signature)
		}
		key := hmac.New(sha256.New, []byte("WebAppData"))
		key.Write([]byte(token))
		mac := hmac.New(sha256.New, key.Sum(nil))
		mac.Write([]byte(check + "\nuser=" + user))
		return query + "&hash=" + hex.EncodeToString(mac.Sum(nil))
	}
	valid := sign(0, user, "")
	for _, tc := range []struct {
		name, path, header string
		server             *Server
		status             int
	}{
		{"valid", api, valid, s, 200},
		{"signature", api, sign(0, user, "sample_-"), s, 200},
		{"wrong operator", api, sign(0, `{"id":4503599627370494}`, ""), s, 403},
		{"extra JSON", api, sign(0, user+"{}", ""), s, 403},
		{"expired", api, sign(-time.Hour-time.Second, user, ""), s, 403},
		{"future", api, sign(2*time.Minute, user, ""), s, 403},
		{"tampered", api, strings.Replace(valid, "true", "false", 1), s, 403},
		{"duplicate", api, valid + "&%75ser=x", s, 403},
		{"bad escape", api, valid + "&extra=%a", s, 403},
		{"decoded control", api, sign(0, user, "line\rbreak"), s, 403},
		{"too large", api, valid + strings.Repeat("x", 8192), s, 403},
		{"query", api + "?" + valid, "", s, 403},
		{"unknown API", "/mini/api/unknown", "", s, 403},
		{"authorized unknown", "/mini/api/unknown", valid, s, 404},
		{"disabled API", api, valid, disabled, 404},
		{"disabled shell", "/mini", "", disabled, 404},
		{"shell", "/mini", "", s, 200},
		{"shell slash", "/mini/", "", s, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, r := httptest.NewRecorder(), httptest.NewRequest("GET", tc.path, nil)
			r.Header.Set(initDataHeader, tc.header)
			tc.server.ServeHTTP(w, r)
			if w.Code != tc.status || upstream.Len() != 0 || reads.Load() != 0 {
				t.Fatalf("status=%d, want %d, upstream=%d/%d", w.Code, tc.status, upstream.Len(), reads.Load())
			}
			for key, want := range map[string]string{"Content-Security-Policy": contentPolicy,
				"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "Cache-Control": "no-store"} {
				if w.Header().Get(key) != want {
					t.Errorf("incorrect %s header", key)
				}
			}
			switch {
			case w.Code == 403 && w.Body.String() != `{"error":"forbidden"}`, w.Code == 404 && w.Body.String() != `{"error":"not found"}`:
				t.Error("unexpected error body")
			case w.Code == 200 && r.URL.Path == api:
				var out bootstrap
				if json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.OK || out.Yard != cfg.Yard || out.BotUsername != "fixture_bot" ||
					out.Lang != "ru" || out.Strings["mini.parcels"] != "Посылки" || len(out.Strings) != 5 {
					t.Error("invalid bootstrap")
				}
			case w.Code == 200:
				body := w.Body.String()
				if !strings.Contains(body, "https://telegram.org/js/telegram-web-app.js") ||
					!strings.Contains(body, "#161718") || !strings.Contains(body, "webApp?.ready()") ||
					strings.Contains(body, cfg.Yard) || strings.Contains(body, "fixture_bot") || strings.Contains(body, token) {
					t.Error("shell must embed the assets and omit private metadata")
				}
			}
		})
	}
}
