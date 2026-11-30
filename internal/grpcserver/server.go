// Package grpcserver реализует gRPC-сервер сервиса сокращения URL.
// Аутентификация выполняется AuthInterceptor: интерсептор верифицирует
// подпись и кладёт userID в контекст через middleware.ContextWithUserID.
// Хендлеры только читают userID из контекста.
package grpcserver

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Knapptan/Y-URL-shortener/internal/middleware"
	"github.com/Knapptan/Y-URL-shortener/internal/model"
	"github.com/Knapptan/Y-URL-shortener/internal/service"
	pb "github.com/Knapptan/Y-URL-shortener/proto"
)

// urlService — минимальный контракт бизнес-логики, нужный gRPC-фасаду.
type urlService interface {
	Shorten(originalURL, userID string) (string, bool, error)
	GetOriginal(id string) (string, bool, bool, error)
	GetUserURLs(userID string) ([]model.URLRecord, error)
}

// Server — реализация ShortenerService.
type Server struct {
	pb.UnimplementedShortenerServiceServer
	svc     urlService
	baseURL string
}

// NewServer создаёт gRPC-сервер.
// secret не нужен — HMAC-проверка в AuthInterceptor.
func NewServer(svc urlService, baseURL string) *Server {
	return &Server{svc: svc, baseURL: baseURL}
}

// ShortenURL сокращает URL текущего пользователя.
func (s *Server) ShortenURL(ctx context.Context, req *pb.URLShortenRequest) (*pb.URLShortenResponse, error) {
	userID, ok := middleware.UserIDFromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "unauthorized")
	}

	id, _, err := s.svc.Shorten(req.GetUrl(), userID)
	if err != nil {
		return nil, toStatus(err)
	}
	return pb.URLShortenResponse_builder{Result: s.baseURL + "/" + id}.Build(), nil
}

// ExpandURL возвращает оригинальный URL по короткому ID.
func (s *Server) ExpandURL(_ context.Context, req *pb.URLExpandRequest) (*pb.URLExpandResponse, error) {
	if req.GetId() == "" {
		return nil, status.Error(codes.InvalidArgument, "id is required")
	}

	originalURL, ok, deleted, err := s.svc.GetOriginal(req.GetId())
	if err != nil {
		return nil, toStatus(err)
	}
	if !ok || deleted {
		return nil, status.Error(codes.NotFound, "url not found")
	}
	return pb.URLExpandResponse_builder{Result: originalURL}.Build(), nil
}

// ListUserURLs возвращает все не удалённые URL текущего пользователя.
func (s *Server) ListUserURLs(ctx context.Context, _ *pb.ListUserURLsRequest) (*pb.UserURLsResponse, error) {
	userID, ok := middleware.UserIDFromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "unauthorized")
	}

	records, err := s.svc.GetUserURLs(userID)
	if err != nil {
		return nil, toStatus(err)
	}

	builder := pb.UserURLsResponse_builder{}
	for _, rec := range records {
		builder.Url = append(builder.Url, pb.URLData_builder{
			ShortUrl:    s.baseURL + "/" + rec.ID,
			OriginalUrl: rec.OriginalURL,
		}.Build())
	}
	return builder.Build(), nil
}

// toStatus маппит ошибку сервиса в gRPC-статус.
func toStatus(err error) error {
	switch {
	case errors.Is(err, service.ErrEmptyURL):
		return status.Error(codes.InvalidArgument, "url must not be empty")
	case errors.Is(err, service.ErrEmptyUserID):
		return status.Error(codes.InvalidArgument, "user id must not be empty")
	default:
		return status.Error(codes.Internal, "internal error")
	}
}
