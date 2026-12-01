package middleware

import (
	"net/http"

	"github.com/Knapptan/Y-URL-shortener/internal/auth"
)

// AuthMiddleware проверяет или создаёт куку с userID.
//
// Логика:
//   - Нет куки          → выпустить новую
//   - Кука невалидна    → выпустить новую (перевыпуск)
//   - Кука валидна, но userID пустой → 401 Unauthorized
//   - Кука валидна с userID → передать userID в контекст
func AuthMiddleware(secret string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookie, err := r.Cookie(auth.CookieName)
			if err != nil {
				userID := auth.GenerateUserID()
				auth.SetUserCookie(w, userID, secret)
				next.ServeHTTP(w, r.WithContext(ContextWithUserID(r.Context(), userID)))
				return
			}

			userID, verr := auth.VerifyUserID(cookie.Value, secret)
			if verr != nil {
				userID = auth.GenerateUserID()
				auth.SetUserCookie(w, userID, secret)
				next.ServeHTTP(w, r.WithContext(ContextWithUserID(r.Context(), userID)))
				return
			}
			if userID == "" {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}

			next.ServeHTTP(w, r.WithContext(ContextWithUserID(r.Context(), userID)))
		})
	}
}
