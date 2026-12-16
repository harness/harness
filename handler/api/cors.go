package api

import (
	"crypto/subtle"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/drone/drone/core"
	"github.com/drone/drone/handler/api/request"
	"github.com/drone/drone/logger"
	"github.com/go-chi/cors"
	"github.com/sirupsen/logrus"
	"golang.org/x/net/idna"
)

// browserSecurity runs after authentication. Cookies are ambient browser
// credentials; an explicitly supplied, authenticated API token is not.
func browserSecurity(system *core.System) func(http.Handler) http.Handler {
	var publicOrigin httpOrigin
	if system != nil {
		publicOrigin = parsedOrigin(system.Proto+"://"+system.Host, true)
		if publicOrigin == (httpOrigin{}) {
			logrus.Warn("invalid Drone public origin; check DRONE_SERVER_PROTO and DRONE_SERVER_HOST")
		}
	}
	c := cors.New(cors.Options{
		AllowOriginFunc: func(r *http.Request, origin string) bool {
			if len(r.Header.Values("Origin")) != 1 {
				return false
			}
			candidate := parsedOrigin(origin, false)
			if origin != "null" && candidate == (httpOrigin{}) {
				return false
			}
			if authenticatedAPIToken(r) || (candidate != (httpOrigin{}) && candidate == publicOrigin) {
				return true
			}
			// A query token is on the preflight URL and was checked above. A
			// preflight only announces Authorization; the actual request carries it.
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				for _, header := range strings.Split(r.Header.Get("Access-Control-Request-Headers"), ",") {
					if strings.EqualFold(strings.TrimSpace(header), "Authorization") {
						return true
					}
				}
			}
			return false
		},
		AllowedMethods:   []string{"GET", "POST", "PATCH", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token"},
		ExposedHeaders:   []string{"Link"},
		AllowCredentials: true,
		MaxAge:           300,
	})
	return func(next http.Handler) http.Handler {
		guard := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
			default:
				if !authenticatedAPIToken(r) && !trustedBrowserRequest(r, publicOrigin) {
					if origin := parsedOrigin(r.Header.Get("Origin"), false); origin != (httpOrigin{}) {
						logger.FromRequest(r).WithField("origin_host", origin.host).Debug("rejected browser write origin")
					}
					http.Error(w, "cross-origin request forbidden", http.StatusForbidden)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
		handler := c.Handler(guard)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "Authorization")
			handler.ServeHTTP(w, r)
		})
	}
}

func authenticatedAPIToken(r *http.Request) bool {
	// Match session.Get's precedence and support legacy access_token clients.
	token := r.Header.Get("Authorization")
	if token == "" {
		token = r.FormValue("access_token")
	}
	token = strings.TrimPrefix(token, "Bearer ")
	user, ok := request.UserFrom(r.Context())
	// Do not exempt a request merely because it supplies a token:
	// it must match the authenticated user's API token, never a session cookie.
	return ok && user != nil && token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(user.Hash)) == 1
}

func trustedBrowserRequest(r *http.Request, publicOrigin httpOrigin) bool {
	origins := r.Header.Values("Origin")
	sites := r.Header.Values("Sec-Fetch-Site")
	browserSameOrigin := len(sites) == 1 && sites[0] == "same-origin"
	switch {
	case len(origins) > 1:
		return false
	case len(origins) == 1 && origins[0] != "null":
		origin := parsedOrigin(origins[0], false)
		if origin == (httpOrigin{}) {
			return false
		}
		if origin == publicOrigin {
			return true
		}
		// The browser can establish same-origin writes on an alternate hostname
		// even when a reverse proxy rewrites Host. CORS still uses publicOrigin.
		publicOrigin = origin
		if !browserSameOrigin {
			return false
		}
	case len(origins) == 1:
		// Referrer-Policy: no-referrer can produce Origin: null on same-origin
		// writes. Require the browser's same-origin signal for those requests.
		if publicOrigin == (httpOrigin{}) || !browserSameOrigin {
			return false
		}
	case len(sites) != 0:
		// Some older clients omit Origin. Use whatever browser metadata they send.
		if len(sites) != 1 || (sites[0] != "same-origin" && sites[0] != "none") {
			return false
		}
	}
	if referers := r.Header.Values("Referer"); len(referers) != 0 {
		return publicOrigin != (httpOrigin{}) && len(referers) == 1 && parsedOrigin(referers[0], true) == publicOrigin
	}
	return true
}

type httpOrigin struct {
	scheme, host, port string
}

func parsedOrigin(raw string, allowPath bool) httpOrigin {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.Contains(raw, "#") {
		return httpOrigin{}
	}
	if !allowPath && (u.Path != "" || u.RawQuery != "" || u.ForceQuery) {
		return httpOrigin{}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return httpOrigin{}
	}
	host := u.Hostname()
	// Browsers accept ASCII hostnames such as drone_server even when IDNA's
	// DNS label checks reject them. Keep the fallback to domain characters.
	if addr, err := netip.ParseAddr(host); err == nil {
		host = addr.String()
	} else if ascii, err := idna.Lookup.ToASCII(host); err == nil && ascii != "" {
		host = ascii
	} else if strings.ContainsFunc(host, func(r rune) bool {
		return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' ||
			r == '.' || r == '-' || r == '_')
	}) {
		return httpOrigin{}
	}
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	return httpOrigin{scheme: u.Scheme, host: strings.ToLower(host), port: port}
}
