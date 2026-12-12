package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"webhooklens/internal/api"
	"webhooklens/internal/cache"
	"webhooklens/internal/config"
	"webhooklens/internal/mailer"
	"webhooklens/internal/observability"
	"webhooklens/internal/store/postgres"
	"webhooklens/internal/worker"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("invalid_configuration", "error", err)
		os.Exit(1)
	}

	logger := observability.NewLogger(cfg.LogFormat)
	slog.SetDefault(logger)
	metrics := observability.NewMetrics()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("server_initializing", "port", cfg.Port, "env", cfg.AppEnv)

	// Initialize PostgreSQL store
	pgStore, err := postgres.New(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("postgres_init_failed", "error", err)
		os.Exit(1)
	}
	defer pgStore.Close()
	logger.Info("postgres_connected")

	// Initialize Redis cache and pub/sub
	redisCache, err := cache.NewRedisCache(ctx, cfg.RedisURL)
	if err != nil {
		logger.Error("redis_init_failed", "error", err)
		os.Exit(1)
	}
	defer redisCache.Close()
	logger.Info("redis_connected")

	// Initialize mailer service
	mailService := mailer.New(cfg)

	// Start async Redis Pub/Sub broadcaster pool
	workerPool := worker.NewPool(redisCache, cfg.WorkerPoolSize, cfg.WorkerBufferSize, logger, metrics)
	workerPool.Start()

	// Start PostgreSQL transactional outbox forwarder (FOR UPDATE SKIP LOCKED)
	forwarder := worker.NewForwarder(pgStore, worker.ForwarderConfig{
		PollInterval: cfg.ForwarderPollInterval,
		BatchSize:    cfg.ForwarderBatchSize,
		Concurrency:  cfg.ForwarderConcurrency,
	}, logger, metrics)
	forwarder.Start(ctx)

	// Start periodic log retention cleanup worker
	retentionCleaner := worker.NewRetentionCleaner(pgStore, cfg.RetentionInterval, 1000, logger, metrics)
	retentionCleaner.Start(ctx)

	// Initialize HTTP router
	router := api.NewRouter(api.RouterDependencies{
		Store:       pgStore,
		Cache:       redisCache,
		WorkerPool:  workerPool,
		Config:      cfg,
		Mailer:      mailService,
		ShutdownCtx: ctx,
		Logger:      logger,
		Metrics:     metrics,
	})

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	serverErrCh := make(chan error, 1)
	go func() {
		logger.Info("server_listening", "addr", "http://localhost:"+cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown_signal_received")
	case err := <-serverErrCh:
		logger.Error("http_server_crashed", "error", err)
		os.Exit(1)
	}

	// Graceful shutdown sequence
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelShutdown()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("http_server_shutdown_failed", "error", err)
	} else {
		logger.Info("http_server_stopped")
	}

	if err := workerPool.Stop(shutdownCtx); err != nil {
		logger.Warn("publish_pool_shutdown_error", "error", err)
	}

	forwarder.Wait()
	retentionCleaner.Wait()

	logger.Info("server_terminated_cleanly")
}
