package handler

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Knapptan/Y-URL-shortener/internal/service"
	"github.com/stretchr/testify/assert"
)

type mockStatsService struct {
	statsFunc func() (service.Stats, error)
}

func (m *mockStatsService) Stats() (service.Stats, error) {
	if m.statsFunc != nil {
		return m.statsFunc()
	}
	return service.Stats{}, nil
}

func TestInternalStatsHandler(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		h := NewInternalStatsHandler(&mockStatsService{
			statsFunc: func() (service.Stats, error) {
				return service.Stats{URLs: 10, Users: 3}, nil
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/internal/stats", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, `{"urls":10,"users":3}`, w.Body.String())
	})

	t.Run("service error", func(t *testing.T) {
		h := NewInternalStatsHandler(&mockStatsService{
			statsFunc: func() (service.Stats, error) {
				return service.Stats{}, errors.New("db error")
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/internal/stats", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}
