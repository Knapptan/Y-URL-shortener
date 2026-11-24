// Package grpcserver реализует gRPC-сервер сервиса сокращения URL.
// Бизнес-логика делегируется service.URLService — тому же, что использует HTTP.
package grpcserver

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/Knapptan/Y-URL-shortener/internal/auth"
	"github.com/Knapptan/Y-URL-shortener/internal/model"
	"github.com/Knapptan/Y-URL-shortener/internal/service"
	pb "github.com/Knapptan/Y-URL-shortener/proto"
)

// urlService — минимальный контракт бизнес-логики, нужный gRPC-фасаду.
// Реализация по умолчанию — *service.URLService (передаётся из app.Run).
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
	secret  string // HMAC-секрет для проверки user_id (тот же, что в cookie)
}

// NewServer создаёт gRPC-сервер.
// secret — cfg.SecretKey из конфигурации приложения.
func NewServer(svc urlService, baseURL, secret string) *Server {
	return &Server{svc: svc, baseURL: baseURL, secret: secret}
}

// extractUserID извлекает и верифицирует user_id из metadata.authorization.
// Поддерживаемые форматы: "<userID>:<sig>", "user_id=<...>", "Bearer <...>".
func (s *Server) extractUserID(ctx context.Context) (string, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return "", status.Error(codes.Unauthenticated, "missing metadata")
	}
	values := md.Get("authorization")
	if len(values) == 0 {
		return "", status.Error(codes.Unauthenticated, "missing authorization")
	}

	raw := strings.TrimSpace(values[0])
	raw = strings.TrimPrefix(raw, "Bearer ")
	raw = strings.TrimPrefix(raw, "user_id=")

	userID, err := auth.VerifyUserID(raw, s.secret)
	if err != nil || userID == "" {
		return "", status.Error(codes.Unauthenticated, "invalid authorization")
	}
	return userID, nil
}

// ShortenURL сокращает URL текущего пользователя.
func (s *Server) ShortenURL(ctx context.Context, req *pb.URLShortenRequest) (*pb.URLShortenResponse, error) {
	userID, err := s.extractUserID(ctx)
	if err != nil {
		return nil, err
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
	userID, err := s.extractUserID(ctx)
	if err != nil {
		return nil, err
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

// toStatus маппит ошибку сервиса в gRPC-статус, не раскрывая клиенту детали.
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
