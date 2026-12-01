package middleware

import (
	"net"
	"net/http"
)

// TrustedSubnet разрешает запрос только клиентам из доверенной подсети.
// IP берётся из заголовка X-Real-IP. Отсутствие заголовка, некорректный IP
// или IP вне подсети → 403 Forbidden.
func TrustedSubnet(trusted *net.IPNet) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if trusted == nil {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			ipStr := r.Header.Get("X-Real-IP")
			if ipStr == "" {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			ip := net.ParseIP(ipStr)
			if ip == nil || !trusted.Contains(ip) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
