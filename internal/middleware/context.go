package middleware

import "context"

// contextKey — приватный тип ключей контекста, чтобы избежать коллизий.
type contextKey string

// userIDKey — ключ, по которому хранится идентификатор пользователя.
// Не экспортируется: писать/читать только через ContextWithUserID/UserIDFromContext.
const userIDKey contextKey = "userID"

// ContextWithUserID возвращает копию ctx с сохранённым userID.
func ContextWithUserID(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, userIDKey, userID)
}

// UserIDFromContext извлекает userID из контекста.
// Возвращает false, если значение отсутствует или имеет другой тип.
func UserIDFromContext(ctx context.Context) (string, bool) {
	userID, ok := ctx.Value(userIDKey).(string)
	return userID, ok && userID != ""
}
