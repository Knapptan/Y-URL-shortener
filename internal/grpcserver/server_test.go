package grpcserver

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/Knapptan/Y-URL-shortener/internal/auth"
	"github.com/Knapptan/Y-URL-shortener/internal/model"
	"github.com/Knapptan/Y-URL-shortener/internal/service"
	pb "github.com/Knapptan/Y-URL-shortener/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSecret = "test-secret"

// mockService — реализация urlService (3 метода).
type mockService struct {
	shortenFunc     func(url, userID string) (string, bool, error)
	getOriginalFunc func(id string) (string, bool, bool, error)
	getUserURLsFunc func(userID string) ([]model.URLRecord, error)
}

func (m *mockService) Shorten(url, userID string) (string, bool, error) {
	if m.shortenFunc != nil {
		return m.shortenFunc(url, userID)
	}
	return "abc123", false, nil
}
func (m *mockService) GetOriginal(id string) (string, bool, bool, error) {
	if m.getOriginalFunc != nil {
		return m.getOriginalFunc(id)
	}
	return "", false, false, nil
}
func (m *mockService) GetUserURLs(userID string) ([]model.URLRecord, error) {
	if m.getUserURLsFunc != nil {
		return m.getUserURLsFunc(userID)
	}
	return nil, nil
}

// Скомпилируй-проверка: реальный сервис удовлетворяет интерфейсу.
var _ urlService = (*service.URLService)(nil)

func ctxWithAuth(t *testing.T, userID string) context.Context {
	t.Helper()
	signed := auth.SignUserID(userID, testSecret)
	md := metadata.New(map[string]string{"authorization": signed})
	return metadata.NewIncomingContext(context.Background(), md)
}

func TestExtractUserID(t *testing.T) {
	s := &Server{secret: testSecret}
	signed := auth.SignUserID("user-1", testSecret)

	cases := []struct {
		name     string
		value    string
		wantUser string
		wantCode codes.Code
	}{
		{"valid", signed, "user-1", codes.OK},
		{"user_id prefix", "user_id=" + signed, "user-1", codes.OK},
		{"Bearer prefix", "Bearer " + signed, "user-1", codes.OK},
		{"invalid signature", "user-1:wrong", "", codes.Unauthenticated},
		{"empty", "", "", codes.Unauthenticated},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			md := metadata.New(map[string]string{"authorization": c.value})
			ctx := metadata.NewIncomingContext(context.Background(), md)
			got, err := s.extractUserID(ctx)
			if c.wantCode != codes.OK {
				assert.Equal(t, c.wantCode, status.Code(err))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.wantUser, got)
		})
	}
}

func TestShortenURL(t *testing.T) {
	t.Run("unauthorized", func(t *testing.T) {
		s := NewServer(&mockService{}, "http://short", testSecret)
		req := pb.URLShortenRequest_builder{Url: "https://ya.ru"}.Build()
		_, err := s.ShortenURL(context.Background(), req)
		assert.Equal(t, codes.Unauthenticated, status.Code(err))
	})

	t.Run("success", func(t *testing.T) {
		s := NewServer(&mockService{}, "http://short", testSecret)
		req := pb.URLShortenRequest_builder{Url: "https://ya.ru"}.Build()
		resp, err := s.ShortenURL(ctxWithAuth(t, "u1"), req)
		require.NoError(t, err)
		assert.Equal(t, "http://short/abc123", resp.GetResult())
	})

	t.Run("empty URL maps to InvalidArgument", func(t *testing.T) {
		s := NewServer(&mockService{
			shortenFunc: func(_, _ string) (string, bool, error) {
				return "", false, service.ErrEmptyURL
			},
		}, "http://short", testSecret)
		req := pb.URLShortenRequest_builder{Url: ""}.Build()
		_, err := s.ShortenURL(ctxWithAuth(t, "u1"), req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("internal error does not leak details", func(t *testing.T) {
		s := NewServer(&mockService{
			shortenFunc: func(_, _ string) (string, bool, error) {
				return "", false, errors.New("pq: duplicate key value violates unique constraint")
			},
		}, "http://short", testSecret)
		req := pb.URLShortenRequest_builder{Url: "https://ya.ru"}.Build()
		_, err := s.ShortenURL(ctxWithAuth(t, "u1"), req)
		require.Error(t, err)
		assert.Equal(t, codes.Internal, status.Code(err))
		assert.NotContains(t, status.Convert(err).Message(), "pq:")
	})
}

func TestExpandURL(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		s := NewServer(&mockService{
			getOriginalFunc: func(_ string) (string, bool, bool, error) {
				return "https://ya.ru", true, false, nil
			},
		}, "http://short", testSecret)
		req := pb.URLExpandRequest_builder{Id: "abc"}.Build()
		resp, err := s.ExpandURL(context.Background(), req)
		require.NoError(t, err)
		assert.Equal(t, "https://ya.ru", resp.GetResult())
	})

	t.Run("empty id", func(t *testing.T) {
		s := NewServer(&mockService{}, "http://short", testSecret)
		req := pb.URLExpandRequest_builder{Id: ""}.Build()
		_, err := s.ExpandURL(context.Background(), req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("not found", func(t *testing.T) {
		s := NewServer(&mockService{
			getOriginalFunc: func(_ string) (string, bool, bool, error) {
				return "", false, false, nil
			},
		}, "http://short", testSecret)
		req := pb.URLExpandRequest_builder{Id: "missing"}.Build()
		_, err := s.ExpandURL(context.Background(), req)
		assert.Equal(t, codes.NotFound, status.Code(err))
	})
}

func TestListUserURLs(t *testing.T) {
	s := NewServer(&mockService{
		getUserURLsFunc: func(_ string) ([]model.URLRecord, error) {
			return []model.URLRecord{
				{ID: "a", OriginalURL: "https://ya.ru"},
				{ID: "b", OriginalURL: "https://google.com"},
			}, nil
		},
	}, "http://short", testSecret)

	req := pb.ListUserURLsRequest_builder{}.Build()
	resp, err := s.ListUserURLs(ctxWithAuth(t, "u1"), req)
	require.NoError(t, err)
	require.Len(t, resp.GetUrl(), 2)
	assert.Equal(t, "http://short/a", resp.GetUrl()[0].GetShortUrl())
	assert.Equal(t, "https://ya.ru", resp.GetUrl()[0].GetOriginalUrl())
}
