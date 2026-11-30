package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/Knapptan/Y-URL-shortener/internal/service"
)

// statsService — минимальный контракт бизнес-логики, нужный stats-хендлеру.
type statsService interface {
	Stats() (service.Stats, error)
}

// statsResponse — тело ответа GET /api/internal/stats.
type statsResponse struct {
	URLs  int `json:"urls"`
	Users int `json:"users"`
}

// InternalStatsHandler — обработчик GET /api/internal/stats.
// Проверка доверенной подсети выполняется middleware.TrustedSubnet.
type InternalStatsHandler struct {
	service statsService
}

// NewInternalStatsHandler создаёт обработчик.
func NewInternalStatsHandler(svc statsService) *InternalStatsHandler {
	return &InternalStatsHandler{service: svc}
}

// ServeHTTP возвращает агрегированную статистику.
func (h *InternalStatsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	stats, err := h.service.Stats()
	if err != nil {
		slog.Error("Failed to get stats", "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	resp := statsResponse{URLs: stats.URLs, Users: stats.Users}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		slog.Error("Failed to encode stats response", "error", err)
	}
}
