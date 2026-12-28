package api

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/drone/drone/core"
	"github.com/drone/drone/mock"
	"github.com/drone/drone/session"
	"github.com/golang/mock/gomock"
)

func TestHandlerRejectsCrossOriginWrites(t *testing.T) {
	controller := gomock.NewController(t)
	session := mock.NewMockSession(controller)
	session.EXPECT().Get(gomock.Any()).Return(&core.User{ID: 1, Login: "admin", Admin: true}, nil).AnyTimes()
	users := mock.NewMockUserStore(controller)
	users.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, *core.User) error {
		t.Fatal("cross-origin request reached a state-changing handler")
		return nil
	}).AnyTimes()
	server := Server{
		Session: session, Users: users,
		System: &core.System{Proto: "https", Host: "ci.example.com", Link: "https://ci.example.com"},
	}
	// A simple POST can send same-site cookies without a CORS preflight.
	// Denying response access alone must not leave the write authorized.
	r := httptest.NewRequest(http.MethodPost, "https://ci.example.com/users/", strings.NewReader(`{"login":"attacker","admin":true,"machine":true}`))
	r.Header.Set("Origin", "https://evil.example.com")
	r.Header.Set("Content-Type", "text/plain")
	r.AddCookie(&http.Cookie{Name: "_session_", Value: "test-session"})
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("want cross-origin write rejected, got %d", w.Code)
	}
}

func TestHandlerAllowsTrustedWrites(t *testing.T) {
	for _, origin := range []string{"", "https://ci.example.com"} {
		t.Run(origin, func(t *testing.T) {
			controller := gomock.NewController(t)
			session := mock.NewMockSession(controller)
			session.EXPECT().Get(gomock.Any()).Return(&core.User{ID: 1, Login: "admin", Admin: true}, nil)
			users := mock.NewMockUserStore(controller)
			users.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
			sender := mock.NewMockWebhookSender(controller)
			sender.EXPECT().Send(gomock.Any(), gomock.Any()).Return(nil)
			server := Server{
				Session: session, Users: users, Webhook: sender,
				System: &core.System{Proto: "https", Host: "ci.example.com", Link: "https://ci.example.com"},
			}
			r := httptest.NewRequest(http.MethodPost, "https://ci.example.com/users/", strings.NewReader(`{"login":"machine","machine":true}`))
			if origin != "" {
				r.Header.Set("Origin", origin)
			}
			w := httptest.NewRecorder()
			server.Handler().ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("trusted write failed: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestHandlerCORS(t *testing.T) {
	controller := gomock.NewController(t)
	session := mock.NewMockSession(controller)
	session.EXPECT().Get(gomock.Any()).Return(nil, nil).AnyTimes()
	server := Server{
		Session: session,
		System:  &core.System{Proto: "https", Host: "ci.example.com", Link: "https://ci.example.com"},
	}
	handler := server.Handler()
	for _, origin := range []string{
		"https://ci.example.com", "https://evil.example.com", "https://attacker.invalid",
		"https://ci.example.com.attacker.invalid", "http://ci.example.com", "https://ci.example.com:444", "null", "",
	} {
		for _, method := range []string{http.MethodGet, http.MethodOptions} {
			t.Run(method+"/"+origin, func(t *testing.T) {
				r := httptest.NewRequest(method, "https://ci.example.com/user", nil)
				r.Header.Set("Origin", origin)
				if method == http.MethodOptions {
					r.Header.Set("Access-Control-Request-Method", http.MethodPost)
					r.Header.Set("Access-Control-Request-Headers", "Content-Type")
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				if origin == "https://ci.example.com" || (method == http.MethodOptions && origin != "") {
					if got := w.Header().Get("Access-Control-Allow-Origin"); got != origin {
						t.Errorf("want allowed origin %q, got %q", origin, got)
					}
					if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
						t.Errorf("want credentials for the server origin, got %q", got)
					}
				} else if w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Access-Control-Allow-Credentials") != "" {
					t.Fatal("untrusted origin received credentialed CORS access")
				}
				if method == http.MethodGet && w.Code != http.StatusUnauthorized {
					t.Errorf("normal API authentication changed: got status %d", w.Code)
				}
			})
		}
	}
}

func TestHandlerBrowserWriteProtection(t *testing.T) {
	for _, tt := range []struct {
		name    string
		headers http.Header
		allowed bool
		query   string
	}{
		{"public origin behind proxy", http.Header{"Origin": {"https://ci.example.com"}}, true, ""},
		{"equivalent default port", http.Header{"Origin": {"https://CI.EXAMPLE.COM:443"}}, true, ""},
		{"cross origin cookie", http.Header{"Origin": {"https://evil.example.com"}}, false, ""},
		{"null origin cookie", http.Header{"Origin": {"null"}}, false, ""},
		{"null origin same origin", http.Header{"Origin": {"null"}, "Sec-Fetch-Site": {"same-origin"}}, true, ""},
		{"null origin cross site", http.Header{"Origin": {"null"}, "Sec-Fetch-Site": {"cross-site"}}, false, ""},
		{"null origin sibling site", http.Header{"Origin": {"null"}, "Sec-Fetch-Site": {"same-site"}}, false, ""},
		{"null origin direct navigation", http.Header{"Origin": {"null"}, "Sec-Fetch-Site": {"none"}}, false, ""},
		{"null origin duplicate fetch sites", http.Header{"Origin": {"null"}, "Sec-Fetch-Site": {"same-origin", "same-origin"}}, false, ""},
		{"null origin wrong referer", http.Header{"Origin": {"null"}, "Sec-Fetch-Site": {"same-origin"}, "Referer": {"https://evil.example.com/form"}}, false, ""},
		{"empty origin", http.Header{"Origin": {""}}, false, ""},
		{"duplicate origins", http.Header{"Origin": {"https://ci.example.com", "https://evil.example.com"}}, false, ""},
		{"origin with credentials", http.Header{"Origin": {"https://evil@ci.example.com"}}, false, ""},
		{"origin with path", http.Header{"Origin": {"https://ci.example.com/"}}, false, ""},
		{"wrong scheme", http.Header{"Origin": {"http://ci.example.com"}}, false, ""},
		{"wrong port", http.Header{"Origin": {"https://ci.example.com:444"}}, false, ""},
		{"non-browser without provenance headers", nil, true, ""},
		{"missing origin cross site", http.Header{"Sec-Fetch-Site": {"cross-site"}}, false, ""},
		{"missing origin sibling site", http.Header{"Sec-Fetch-Site": {"same-site"}}, false, ""},
		{"missing origin same origin", http.Header{"Sec-Fetch-Site": {"same-origin"}}, true, ""},
		{"missing origin trusted referer", http.Header{"Referer": {"https://ci.example.com/pipelines?tab=builds"}}, true, ""},
		{"missing origin hostile referer", http.Header{"Referer": {"https://evil.example.com/form"}}, false, ""},
		{"metadata cannot override referer", http.Header{"Sec-Fetch-Site": {"same-origin"}, "Referer": {"https://evil.example.com/form"}}, false, ""},
		{"forwarded host cannot grant trust", http.Header{"Origin": {"https://evil.example.com"}, "X-Forwarded-Host": {"evil.example.com"}, "X-Forwarded-Proto": {"https"}}, false, ""},
		{"alternate from a sibling site", http.Header{"Origin": {"https://alternate.example.com"}, "Sec-Fetch-Site": {"same-site"}}, false, ""},
		{"alternate with inconsistent referer", http.Header{"Origin": {"https://alternate.example.com"}, "Sec-Fetch-Site": {"same-origin"}, "Referer": {"https://ci.example.com/settings"}}, false, ""},
		{"bearer token cross origin", http.Header{"Origin": {"https://client.example.net"}, "Authorization": {"Bearer api-token"}}, true, ""},
		{"legacy header token cross origin", http.Header{"Origin": {"https://client.example.net"}, "Authorization": {"api-token"}}, true, ""},
		{"invalid token with valid cookie", http.Header{"Origin": {"https://client.example.net"}, "Authorization": {"Bearer invalid"}}, false, ""},
		{"legacy query token", http.Header{"Origin": {"https://client.example.net"}}, true, "?access_token=api-token"},
		{"invalid query token with valid cookie", http.Header{"Origin": {"https://client.example.net"}}, false, "?access_token=invalid"},
		{"invalid header overrides query token", http.Header{"Origin": {"https://client.example.net"}, "Authorization": {"Bearer invalid"}}, false, "?access_token=api-token"},
		{"opaque origin requires explicit token", http.Header{"Origin": {"null"}, "Authorization": {"Bearer api-token"}}, true, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			admin := &core.User{ID: 1, Login: "admin", Admin: true, Hash: "api-token"}
			users := mock.NewMockUserStore(controller)
			users.EXPECT().FindLogin(gomock.Any(), admin.Login).Return(admin, nil).AnyTimes()
			users.EXPECT().FindToken(gomock.Any(), admin.Hash).Return(admin, nil).AnyTimes()
			users.EXPECT().FindToken(gomock.Any(), "invalid").Return(nil, sql.ErrNoRows).AnyTimes()
			sessions := session.New(users, session.NewConfig("test-only-secret", time.Hour, true))
			cookie := httptest.NewRecorder()
			if err := sessions.Create(cookie, admin); err != nil {
				t.Fatal(err)
			}
			sender := mock.NewMockWebhookSender(controller)
			if tt.allowed {
				users.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
				sender.EXPECT().Send(gomock.Any(), gomock.Any()).Return(nil)
			}
			server := Server{Session: sessions, Users: users, Webhook: sender,
				System: &core.System{Proto: "https", Host: "ci.example.com"}}
			// The proxy serves HTTPS publicly and forwards HTTP to an internal host.
			r := httptest.NewRequest(http.MethodPost, "http://drone.internal:8080/users/"+tt.query, strings.NewReader(`{"login":"machine","machine":true}`))
			for name, values := range tt.headers {
				r.Header[name] = values
			}
			r.AddCookie(cookie.Result().Cookies()[0])
			w := httptest.NewRecorder()
			server.Handler().ServeHTTP(w, r)
			want := http.StatusForbidden
			if tt.allowed {
				want = http.StatusOK
			}
			if w.Code != want {
				t.Fatalf("want %d, got %d: %s", want, w.Code, w.Body.String())
			}
			wantOrigin := ""
			if origin := tt.headers.Get("Origin"); tt.allowed && (origin != "null" || tt.headers.Get("Authorization") != "") {
				wantOrigin = origin
			}
			if got := w.Header().Get("Access-Control-Allow-Origin"); got != wantOrigin {
				t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, wantOrigin)
			}
		})
	}
}

func TestHandlerSameOriginFromAlias(t *testing.T) {
	system := &core.System{Proto: "http", Host: "localhost:8080"}
	handler := browserSecurity(system)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	r := httptest.NewRequest(http.MethodPatch, "http://drone.internal/user", nil)
	r.Header.Set("Origin", "https://ci.example.com")
	r.Header.Set("Referer", "https://ci.example.com/settings")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected policy for an alias: %d %v", w.Code, w.Header())
	}
}

func TestHandlerConfiguredPublicOrigin(t *testing.T) {
	for _, tt := range []struct{ proto, host, origin string }{
		{"https", "ci.example.com:8443/", "https://ci.example.com:8443"},
		{"https", "ci.example.com:8443/drone", "https://ci.example.com:8443"},
		{"https", "bücher.example", "https://xn--bcher-kva.example"},
		{"https", "[2001:db8::1]:443", "https://[2001:db8::1]"},
		{"http", "Drone_Server:8080", "http://drone_server:8080"},
		{"https", "ab--cd.example.com", "https://ab--cd.example.com"},
		{"https", "-x.example.com", "https://-x.example.com"},
	} {
		t.Run(tt.host, func(t *testing.T) {
			system := &core.System{Proto: tt.proto, Host: tt.host}
			handler := browserSecurity(system)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
			r := httptest.NewRequest(http.MethodPost, "http://drone.internal/user", nil)
			r.Header.Set("Origin", tt.origin)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != tt.origin {
				t.Fatalf("configured origin was rejected: %d %v", w.Code, w.Header())
			}
			if system.Host != tt.host {
				t.Fatalf("system host changed: %q", system.Host)
			}
		})
	}
}

func TestHandlerFailsClosedWithoutPublicOrigin(t *testing.T) {
	for _, system := range []*core.System{nil, {}, {Proto: "https"}, {Host: "ci.example.com"}, {Proto: "https", Host: "invalid host"}} {
		handler := browserSecurity(system)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodOptions} {
			r := httptest.NewRequest(method, "http://drone.internal/user", nil)
			r.Header.Set("Origin", "https://attacker.example")
			r.Header.Set("Access-Control-Request-Method", "POST")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if (method != http.MethodOptions && w.Header().Get("Access-Control-Allow-Origin") != "") || (method == http.MethodPost && w.Code != http.StatusForbidden) {
				t.Fatalf("missing public origin failed open: %s %d %v", method, w.Code, w.Header())
			}
		}
		r := httptest.NewRequest(http.MethodPost, "http://drone.internal/user", nil)
		r.Header.Set("Origin", "null")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected missing public origin to reject a null origin, got %d", w.Code)
		}
	}
}

func TestHandlerCrossOriginFormToken(t *testing.T) {
	controller := gomock.NewController(t)
	users := mock.NewMockUserStore(controller)
	user := &core.User{ID: 1, Login: "client", Hash: "valid"}
	users.EXPECT().FindLogin(gomock.Any(), user.Login).Return(user, nil)
	users.EXPECT().FindToken(gomock.Any(), "valid").Return(user, nil).Times(2)
	users.EXPECT().FindToken(gomock.Any(), "invalid").Return(nil, sql.ErrNoRows)
	sessions := session.New(users, session.NewConfig("test-only-secret", time.Hour, true))
	handler := (Server{Session: sessions, System: &core.System{Proto: "https", Host: "ci.example.com"}}).Handler()
	cookie := httptest.NewRecorder()
	if err := sessions.Create(cookie, user); err != nil {
		t.Fatal(err)
	}
	const origin = "https://client.example.net"
	const target = "https://ci.example.com/user/token"
	for _, tt := range []struct {
		method, origin, headers string
		allowed                 bool
	}{
		{http.MethodPost, origin, "x-csrf-token", true},
		{http.MethodPatch, origin, "", true},
		{http.MethodPost, origin, "authorization, content-type", true},
		{http.MethodPost, origin, "x-authorization", false},
		{http.MethodTrace, origin, "", false},
		{http.MethodPost, origin + "/invalid", "", false},
	} {
		r := httptest.NewRequest(http.MethodOptions, target, nil)
		r.Header.Set("Origin", tt.origin)
		r.Header.Set("Access-Control-Request-Method", tt.method)
		r.Header.Set("Access-Control-Request-Headers", tt.headers)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		allowed := w.Header().Get("Access-Control-Allow-Origin") == tt.origin && w.Header().Get("Access-Control-Allow-Methods") == tt.method
		if allowed != tt.allowed {
			t.Errorf("unexpected preflight for %s from %q with %q: %v", tt.method, tt.origin, tt.headers, w.Header())
		}
	}
	for _, tt := range []struct {
		name, query, contentType, body string
		status                         int
	}{
		{"urlencoded", "?access_token=invalid", "application/x-www-form-urlencoded", "access_token=valid", http.StatusOK},
		{"multipart", "", "multipart/form-data; boundary=drone", "--drone\r\nContent-Disposition: form-data; name=\"access_token\"\r\n\r\nvalid\r\n--drone--\r\n", http.StatusOK},
		{"invalid token", "?access_token=valid", "application/x-www-form-urlencoded", "access_token=invalid", http.StatusForbidden},
		{"cookie alone", "", "application/x-www-form-urlencoded", "other=value", http.StatusForbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, target+tt.query, strings.NewReader(tt.body))
			r.Header.Set("Origin", origin)
			r.Header.Set("Content-Type", tt.contentType)
			r.Header.Set("X-CSRF-Token", "legacy-client")
			r.AddCookie(cookie.Result().Cookies()[0])
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tt.status {
				t.Fatalf("want %d, got %d: %s", tt.status, w.Code, w.Body.String())
			}
			if got := w.Header().Get("Access-Control-Allow-Origin"); (got == origin) != (tt.status == http.StatusOK) {
				t.Fatalf("unexpected Access-Control-Allow-Origin %q", got)
			}
		})
	}
}
