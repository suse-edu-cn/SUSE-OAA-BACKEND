package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestCORS_Allowlist(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(CORS("https://suseoaa.com", "http://localhost:5173"))
	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	t.Run("白名单内 Origin 允许跨域与凭证", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.Header.Set("Origin", "https://suseoaa.com")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://suseoaa.com" {
			t.Fatalf("expected ACAO https://suseoaa.com, got %q", got)
		}
		if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
			t.Fatalf("expected Allow-Credentials true, got %q", got)
		}
		if got := w.Header().Get("Vary"); got != "Origin" {
			t.Fatalf("expected Vary Origin, got %q", got)
		}
	})

	t.Run("恶意 Origin 绝不反射 ACAO 与 Allow-Credentials", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.Header.Set("Origin", "https://evil.com")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("evil origin must not get ACAO, got %q", got)
		}
		if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "" {
			t.Fatalf("evil origin must not get Allow-Credentials, got %q", got)
		}
	})

	t.Run("白名单内 OPTIONS 预检返回 204", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/ping", nil)
		req.Header.Set("Origin", "http://localhost:5173")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusNoContent {
			t.Fatalf("expected 204 for allowed preflight, got %d", w.Code)
		}
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
			t.Fatalf("expected ACAO http://localhost:5173, got %q", got)
		}
	})

	t.Run("恶意 Origin 的 OPTIONS 预检返回 403 拒绝", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/ping", nil)
		req.Header.Set("Origin", "https://evil.com")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for disallowed preflight, got %d", w.Code)
		}
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("disallowed preflight must not get ACAO, got %q", got)
		}
	})

	t.Run("无 Origin 请求（如服务端/App）正常放行", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("expected empty ACAO without Origin, got %q", got)
		}
	})
}

func TestCORS_DefaultAllowlist(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(CORS())
	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	reqOk := httptest.NewRequest(http.MethodGet, "/ping", nil)
	reqOk.Header.Set("Origin", "https://suseoaa.com")
	wOk := httptest.NewRecorder()
	r.ServeHTTP(wOk, reqOk)
	if got := wOk.Header().Get("Access-Control-Allow-Origin"); got != "https://suseoaa.com" {
		t.Fatalf("expected default allowlist to permit https://suseoaa.com, got %q", got)
	}

	reqBad := httptest.NewRequest(http.MethodGet, "/ping", nil)
	reqBad.Header.Set("Origin", "https://attacker.example")
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	if got := wBad.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("expected default allowlist to reject unknown origin, got %q", got)
	}
}
