package middleware

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func TestRateLimit_SingleRequest(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer rdb.Close()

	r := gin.New()
	r.Use(RateLimit(rdb, "test_single", 2, time.Minute))
	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.RemoteAddr = "192.168.1.100:12345"

	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("预期返回 200，实际返回: %d", w.Code)
	}
	t.Logf("第一次请求成功放行，状态码: %d，响应内容: %s", w.Code, w.Body.String())
}

func TestRateLimit_Concurrent(t *testing.T) {

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer rdb.Close()

	const limit = 5
	r := gin.New()
	r.Use(RateLimit(rdb, "test_100_burst", limit, time.Minute))
	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	const totalRequests = 1000
	var passCount atomic.Int64
	var blockCount atomic.Int64

	var wg sync.WaitGroup
	for range totalRequests {
		wg.Go(func() {

			req := httptest.NewRequest(http.MethodGet, "/ping", nil)
			req.RemoteAddr = "192.168.1.100:12345"

			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code == http.StatusOK {
				passCount.Add(1)
			} else if w.Code == http.StatusTooManyRequests {
				blockCount.Add(1)
			}
		})
	}

	wg.Wait()

	t.Logf("100 并发完成！放行通过: %d 次，拦截阻止: %d 次", passCount.Load(), blockCount.Load())

	if passCount.Load() != limit {
		t.Fatalf("预期放行 %d 次，但实际放行了 %d 次（发生超卖漏洞！）", limit, passCount.Load())
	}
	if blockCount.Load() != totalRequests-limit {
		t.Fatalf("预期拦截 %d 次，但实际拦截了 %d 次", totalRequests-limit, blockCount.Load())
	}
}

func TestRateLimit_FallbackOnRedisDown(t *testing.T) {

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer rdb.Close()

	r := gin.New()
	r.Use(RateLimit(rdb, "test_down", 5, time.Minute))
	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	mr.Close()

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.RemoteAddr = "192.168.1.100:12345"
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("预期 Redis 宕机时自动降级放行（返回 200），但实际返回了状态码: %d", w.Code)
	}

	t.Logf("容灾演练成功！Redis 宕机时接口成功降级放行，返回状态码: %d", w.Code)
}

func TestRateLimit_RejectSpoofedHeadersFromUntrustedSource(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer rdb.Close()

	const limit = 2
	r := gin.New()
	if err := r.SetTrustedProxies([]string{"127.0.0.1", "::1"}); err != nil {
		t.Fatalf("SetTrustedProxies failed: %v", err)
	}
	r.Use(RateLimit(rdb, "spoof_direct", limit, time.Minute))
	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, c.ClientIP())
	})

	// 攻击者直连（非可信代理），每次请求随机伪造所有代理头，仍必须按真实 RemoteAddr 限流
	fakeIPs := []string{"1.1.1.1", "1.1.1.2", "1.1.1.3", "1.1.1.4"}
	for i, fake := range fakeIPs {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = "203.0.113.9:54321"
		req.Header.Set("Ali-CDN-Real-IP", fake)
		req.Header.Set("X-Real-IP", fake)
		req.Header.Set("X-Forwarded-For", fake)

		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if i < limit {
			if w.Code != http.StatusOK {
				t.Fatalf("第 %d 次请求预期放行(200)，实际状态码: %d", i+1, w.Code)
			}
			if w.Body.String() != "203.0.113.9" {
				t.Fatalf("直连非可信来源应忽略伪造头，预期 IP 203.0.113.9，实际: %s", w.Body.String())
			}
		} else if w.Code != http.StatusTooManyRequests {
			t.Fatalf("第 %d 次请求预期拦截(429)，实际状态码: %d", i+1, w.Code)
		}
	}
}

func TestRateLimit_TrustedProxyRightmostXFF(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer rdb.Close()

	const limit = 2
	r := gin.New()
	if err := r.SetTrustedProxies([]string{"127.0.0.1", "::1"}); err != nil {
		t.Fatalf("SetTrustedProxies failed: %v", err)
	}
	r.Use(RateLimit(rdb, "trusted_proxy", limit, time.Minute))
	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, c.ClientIP())
	})

	// 经过本机可信 Nginx 转发，攻击者在 XFF 最左侧伪造不同 IP + 伪造 Ali-CDN-Real-IP，
	// Nginx 追加真实 IP 203.0.113.10 到末尾，Gin 必须从右往左识别真实 IP
	for i, fakeLeft := range []string{"8.8.8.1", "8.8.8.2", "8.8.8.3"} {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = "127.0.0.1:43210"
		req.Header.Set("Ali-CDN-Real-IP", fakeLeft)
		req.Header.Set("X-Forwarded-For", fakeLeft+", 203.0.113.10")

		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if i < limit {
			if w.Code != http.StatusOK || w.Body.String() != "203.0.113.10" {
				t.Fatalf("第 %d 次预期 200 & IP=203.0.113.10，实际 code=%d body=%s", i+1, w.Code, w.Body.String())
			}
		} else if w.Code != http.StatusTooManyRequests {
			t.Fatalf("第 %d 次预期拦截(429)，实际状态码: %d", i+1, w.Code)
		}
	}

	// 同一个本机 Nginx 转发另一个真实用户 203.0.113.11，必须不受影响正常放行
	otherReq := httptest.NewRequest(http.MethodGet, "/ping", nil)
	otherReq.RemoteAddr = "127.0.0.1:43211"
	otherReq.Header.Set("X-Forwarded-For", "203.0.113.11")
	otherW := httptest.NewRecorder()
	r.ServeHTTP(otherW, otherReq)
	if otherW.Code != http.StatusOK || otherW.Body.String() != "203.0.113.11" {
		t.Fatalf("同代理下另一用户应独立放行，实际 code=%d body=%s", otherW.Code, otherW.Body.String())
	}
}

func TestRateLimit_TrustedProxyXRealIP(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer rdb.Close()

	const limit = 2
	r := gin.New()
	if err := r.SetTrustedProxies([]string{"127.0.0.1", "::1"}); err != nil {
		t.Fatalf("SetTrustedProxies failed: %v", err)
	}
	r.Use(RateLimit(rdb, "trusted_xrealip", limit, time.Minute))
	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, c.ClientIP())
	})

	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = "127.0.0.1:43210"
		req.Header.Set("X-Real-IP", "198.51.100.20")
		req.Header.Set("Ali-CDN-Real-IP", "9.9.9.9")

		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if i < limit {
			if w.Code != http.StatusOK || w.Body.String() != "198.51.100.20" {
				t.Fatalf("第 %d 次预期 200 & IP=198.51.100.20，实际 code=%d body=%s", i+1, w.Code, w.Body.String())
			}
		} else if w.Code != http.StatusTooManyRequests {
			t.Fatalf("第 %d 次预期拦截(429)，实际状态码: %d", i+1, w.Code)
		}
	}
}

func TestRateLimit_TrustedPlatformCDN(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer rdb.Close()

	const limit = 2
	r := gin.New()
	r.TrustedPlatform = "Ali-CDN-Real-IP"
	r.Use(RateLimit(rdb, "cdn_platform", limit, time.Minute))
	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, c.ClientIP())
	})

	// 显式开启 TrustedPlatform 后，同一真实用户经不同阿里云 CDN 回源节点访问，按 Ali-CDN-Real-IP 聚合限流
	cdnNodes := []string{
		"120.221.1.1:11111",
		"120.221.1.2:22222",
		"120.221.1.3:33333",
		"120.221.1.4:44444",
	}
	for i, node := range cdnNodes {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = node
		req.Header.Set("Ali-CDN-Real-IP", "1.2.3.4")

		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if i < limit {
			if w.Code != http.StatusOK || w.Body.String() != "1.2.3.4" {
				t.Fatalf("第 %d 次预期 200 & IP=1.2.3.4，实际 code=%d body=%s", i+1, w.Code, w.Body.String())
			}
		} else if w.Code != http.StatusTooManyRequests {
			t.Fatalf("第 %d 次预期拦截(429)，实际状态码: %d", i+1, w.Code)
		}
	}
}
