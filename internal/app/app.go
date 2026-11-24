// Package app обеспечивает инициализацию приложения: загрузку конфигурации,
// настройку репозиториев, построение роутера chi и запуск HTTP/HTTPS-сервера
// с корректным graceful shutdown по сигналам.
package app

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	_ "github.com/lib/pq"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/Knapptan/Y-URL-shortener/internal/audit"
	"github.com/Knapptan/Y-URL-shortener/internal/cert"
	"github.com/Knapptan/Y-URL-shortener/internal/config"
	grpcserver "github.com/Knapptan/Y-URL-shortener/internal/grpcserver"
	"github.com/Knapptan/Y-URL-shortener/internal/handler"
	"github.com/Knapptan/Y-URL-shortener/internal/middleware"
	"github.com/Knapptan/Y-URL-shortener/internal/repository"
	"github.com/Knapptan/Y-URL-shortener/internal/service"
	pb "github.com/Knapptan/Y-URL-shortener/proto"
)

// shutdownTimeout — максимальное время ожидания завершения активных запросов.
const shutdownTimeout = 30 * time.Second

// Run запускает HTTP/HTTPS-сервер с graceful shutdown по сигналам
// SIGTERM, SIGINT, SIGQUIT.
func Run(cfg *config.Config) error {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	// === Репозиторий ===
	var repo repository.URLRepository
	var db *sql.DB

	if cfg.DatabaseDSN != "" {
		var err error
		db, err = sql.Open("postgres", cfg.DatabaseDSN)
		if err != nil {
			return fmt.Errorf("open DB: %w", err)
		}
		if err := db.Ping(); err != nil {
			return fmt.Errorf("ping DB: %w", err)
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		m, err := migrate.New("file://"+filepath.Join(cwd, "migrations"), cfg.DatabaseDSN)
		if err != nil {
			return fmt.Errorf("init migrations: %w", err)
		}
		if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
			return fmt.Errorf("apply migrations: %w", err)
		}
		dbRepo, err := repository.NewDBRepository(db)
		if err != nil {
			return fmt.Errorf("init DB repository: %w", err)
		}
		repo = dbRepo
		slog.Info("Using PostgreSQL storage")
	} else if cfg.FileStoragePath != "" {
		fileRepo, err := repository.NewFileRepository(cfg.FileStoragePath)
		if err != nil {
			return fmt.Errorf("init file storage: %w", err)
		}
		repo = fileRepo
		slog.Info("Using file storage", "path", cfg.FileStoragePath)
	} else {
		repo = repository.NewInMemoryRepo()
		slog.Info("Using in-memory storage")
	}

	// Регистрируем деферы в обратном порядке приоритета закрытия:
	// сначала наблюдатели аудита, затем БД.
	if db != nil {
		defer func() {
			if err := db.Close(); err != nil {
				slog.Error("close DB", "error", err)
			}
		}()
	}

	// === Аудит ===
	publisher := audit.NewPublisher()
	if cfg.AuditFile != "" {
		fileObserver, err := audit.NewFileObserver(cfg.AuditFile)
		if err != nil {
			return fmt.Errorf("init audit file: %w", err)
		}
		defer func() {
			if err := fileObserver.Close(); err != nil {
				slog.Error("close audit file", "error", err)
			}
		}()
		publisher.Register(fileObserver)
		slog.Info("audit: file enabled", "path", cfg.AuditFile)
	}
	if cfg.AuditURL != "" {
		httpObserver := audit.NewHTTPObserver(cfg.AuditURL)
		defer func() {
			if err := httpObserver.Close(); err != nil {
				slog.Error("close audit http", "error", err)
			}
		}()
		publisher.Register(httpObserver)
		slog.Info("audit: http enabled", "url", cfg.AuditURL)
	}

	// === Сервис и хендлеры ===
	svc := service.NewURLService(repo, cfg.BaseURL)
	h := handler.NewURLHandler(svc, cfg.BaseURL, publisher)
	pingHandler := handler.NewPingHandler(db)

	// Обработчик внутренней статистики — доступен только из доверенной подсети.
	statsHandler := handler.NewInternalStatsHandler(svc)

	// === Роутер ===
	r := chi.NewRouter()
	r.Use(middleware.AuthMiddleware(cfg.SecretKey))
	r.Use(middleware.LoggingMiddleware)
	r.Use(middleware.GzipMiddleware)

	r.Get("/ping", pingHandler.Ping)
	r.Post("/", h.CreateShortURL)
	r.Post("/api/shorten", h.CreateShortenJSON)
	r.Post("/api/shorten/batch", h.CreateShortenBatch)
	r.Post("/api/shorten/async", h.AsyncShorten)
	r.Get("/api/shorten/result/{correlation_id}", h.GetAsyncResult)
	r.Get("/api/user/urls", h.GetUserURLs)
	r.Delete("/api/user/urls", h.DeleteUserURLs)

	if cfg.TrustedSubnet != "" {
		_, ipnet, err := net.ParseCIDR(cfg.TrustedSubnet)
		if err != nil {
			return fmt.Errorf("parse trusted subnet %q: %w", cfg.TrustedSubnet, err)
		}
		r.Method(http.MethodGet, "/api/internal/stats",
			middleware.TrustedSubnet(ipnet)(statsHandler))
	} else {
		slog.Info("stats endpoint disabled: trusted_subnet is not set")
	}
	r.Get("/{id}", h.RedirectToOriginal)

	httpSrv := &http.Server{
		Addr:              cfg.ServerAddress,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// === gRPC-сервер ===
	var grpcSrv *grpc.Server
	if cfg.GRPCAddress != "" {
		srvOpts := []grpc.ServerOption{
			grpc.UnaryInterceptor(grpcserver.AuthInterceptor(cfg.SecretKey)),
		}
		if cfg.EnableHTTPS {
			tlsCfg, err := cert.ServerTLSConfig()
			if err != nil {
				return fmt.Errorf("grpc tls: %w", err)
			}
			srvOpts = append(srvOpts, grpc.Creds(credentials.NewTLS(tlsCfg)))
		}
		grpcSrv = grpc.NewServer(srvOpts...)
		pb.RegisterShortenerServiceServer(grpcSrv, grpcserver.NewServer(svc, cfg.BaseURL, cfg.SecretKey))
		slog.Info("gRPC server configured", "addr", cfg.GRPCAddress, "tls", cfg.EnableHTTPS)
	}

	ctx, stop := signal.NotifyContext(context.Background(),
		syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	defer stop()

	errCh := make(chan error, 2)

	go func() { errCh <- serve(httpSrv, cfg.EnableHTTPS) }()

	if grpcSrv != nil {
		go func() {
			lis, err := net.Listen("tcp", cfg.GRPCAddress)
			if err != nil {
				errCh <- fmt.Errorf("grpc listen: %w", err)
				return
			}
			slog.Info("starting gRPC server", "addr", cfg.GRPCAddress)
			if err := grpcSrv.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
				errCh <- err
			}
		}()
	}

	select {
	case <-ctx.Done():
		slog.Info("shutdown signal received, draining connections...")
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, grpc.ErrServerStopped) {
			return fmt.Errorf("server: %w", err)
		}
	}

	// === Параллельный graceful shutdown ===
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	var wg sync.WaitGroup
	var httpErr error
	wg.Add(2)

	go func() {
		defer wg.Done()
		httpErr = httpSrv.Shutdown(shutdownCtx)
	}()
	go func() {
		defer wg.Done()
		if grpcSrv != nil {
			grpcSrv.GracefulStop()
		}
	}()

	waitDone := make(chan struct{})
	go func() { wg.Wait(); close(waitDone) }()

	select {
	case <-waitDone:
	case <-shutdownCtx.Done():
		slog.Warn("shutdown timeout exceeded, forcing close")
		_ = httpSrv.Close()
		if grpcSrv != nil {
			grpcSrv.Stop()
		}
		<-waitDone
	}

	if httpErr != nil &&
		!errors.Is(httpErr, http.ErrServerClosed) &&
		!errors.Is(httpErr, context.DeadlineExceeded) {
		slog.Error("http graceful shutdown failed", "error", httpErr)
	}

	slog.Info("shutdown complete")
	return nil
}

// serve запускает сервер в HTTP или HTTPS режиме.
func serve(srv *http.Server, useTLS bool) error {
	if useTLS {
		tlsCfg, err := cert.ServerTLSConfig()
		if err != nil {
			return fmt.Errorf("tls config: %w", err)
		}
		srv.TLSConfig = tlsCfg
		ln, err := tls.Listen("tcp", srv.Addr, tlsCfg)
		if err != nil {
			return fmt.Errorf("tls listen: %w", err)
		}
		slog.Info("starting HTTPS server", "addr", srv.Addr)
		return srv.Serve(ln)
	}
	slog.Info("starting HTTP server", "addr", srv.Addr)
	return srv.ListenAndServe()
}
