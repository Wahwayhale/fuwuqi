package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// SetSecurityHeaders sets baseline HTTP hardening headers. It is shared by the
// API middleware and the static file server in cmd/homeserv so the SPA shell
// gets the same protection as API responses.
// The API listens on 127.0.0.1 and serves the embedded SPA from the same
// origin, so a restrictive same-origin CSP is safe.
func SetSecurityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy",
		"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
			"img-src 'self' data:; connect-src 'self'; font-src 'self'; "+
			"object-src 'none'; base-uri 'self'; frame-ancestors 'none'")
}

func securityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		SetSecurityHeaders(c.Writer.Header())
		c.Next()
	}
}
