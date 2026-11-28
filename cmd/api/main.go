package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/swaggo/http-swagger/v2"

	"github.com/bellala2/TiketEvent/internal/clock"
	"github.com/bellala2/TiketEvent/internal/config"
	"github.com/bellala2/TiketEvent/internal/database"
	"github.com/bellala2/TiketEvent/internal/handler"
	"github.com/bellala2/TiketEvent/internal/logging"
	"github.com/bellala2/TiketEvent/internal/middleware"
	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/repository"
	"github.com/bellala2/TiketEvent/internal/response"
	"github.com/bellala2/TiketEvent/internal/service"
	"github.com/bellala2/TiketEvent/internal/worker"
)

func main() {
	if err := run(); err != nil {
		slog.Error("aplikasi berhenti karena error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logging.Setup("json")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := database.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer func() {
		if err := db.Close(); err != nil {
			slog.Error("gagal menutup koneksi database", "error", err)
		}
	}()

	// ---- Wiring: repository -> service -> handler ----
	clk := clock.System{}
	tokens := service.NewTokenManager(cfg.JWTSecret, time.Hour, clk)

	userRepo := repository.NewUserRepository(db)
	eventRepo := repository.NewEventRepository(db)
	orderRepo := repository.NewOrderRepository(db)
	auditRepo := repository.NewAuditRepository(db)
	idemRepo := repository.NewIdempotencyRepository(db)
	importRepo := repository.NewImportJobRepository(db)
	txManager := repository.NewTxManager(db)
	refreshRepo := repository.NewRefreshTokenRepository(db)

	authSvc := service.NewAuthService(userRepo, tokens).WithRefreshTokens(refreshRepo, 7*24*time.Hour)
	authHandler := handler.NewAuthHandler(authSvc)

	accountSvc := service.NewAccountService(userRepo)
	accountHandler := handler.NewAccountHandler(accountSvc)

	eventSvc := service.NewEventService(eventRepo, orderRepo, auditRepo, txManager, clk)
	eventHandler := handler.NewEventHandler(eventSvc)

	orderSvc := service.NewOrderService(orderRepo, eventRepo, auditRepo, idemRepo, txManager, clk)
	orderHandler := handler.NewOrderHandler(orderSvc)

	expirySvc := service.NewExpiryService(orderRepo, eventRepo, auditRepo, txManager, clk)
	expiryWorker := worker.NewExpiryWorker(expirySvc, 30*time.Second, 100)

	importQueue := make(chan model.ImportTask, cfg.ImportQueueSize) // antrean berkapasitas terbatas
	importSvc := service.NewImportService(importRepo, eventSvc, importQueue, clk)
	importPool := worker.NewImportPool(importQueue, importSvc, cfg.ImportWorkers)
	importHandler := handler.NewImportHandler(importSvc)

	auditSvc := service.NewAuditService(auditRepo)
	auditHandler := handler.NewAuditHandler(auditSvc)

	if err := authSvc.EnsureAdmin(ctx, cfg.AdminEmail, cfg.AdminPassword); err != nil {
		return fmt.Errorf("gagal seed admin: %w", err)
	}

	if n, err := importSvc.FailUnfinished(ctx); err != nil {
		return fmt.Errorf("gagal menandai import job yang terhenti: %w", err)
	} else if n > 0 {
		slog.Warn("import job yang terhenti ditandai failed", "jumlah", n)
	}

	healthHandler := handler.NewHealthHandler(db, importSvc)

	// ---- Middleware yang dipakai ulang di banyak route ----
	authRequired := middleware.Authenticate(tokens)
	authOptional := middleware.OptionalAuthenticate(tokens)
	adminOnly := middleware.RequireRole(model.RoleAdmin)
	customerOnly := middleware.RequireRole(model.RoleCustomer)
	loginRateLimiter := middleware.NewRateLimiter(5, time.Minute, clk)
	refreshRateLimiter := middleware.NewRateLimiter(30, time.Minute, clk)

	// ---- Routing ----
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(middleware.RequestLogger)
	r.Use(middleware.Recoverer)

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		response.WriteError(w, service.NewError(service.CodeNotFound, "Endpoint tidak ditemukan"))
	})

	r.Get("/health", healthHandler.Check)

	r.Get("/swagger/openapi.yaml", func(w http.ResponseWriter, req *http.Request) {
		http.ServeFile(w, req, "./openapi.yaml")
	})

	// 2. Arahkan Swagger UI untuk membaca openapi.yaml tersebut
	r.Get("/swagger/*", httpSwagger.Handler(
		httpSwagger.URL("http://localhost:"+cfg.Port+"/swagger/openapi.yaml"),
	))

	r.Route("/api/v1", func(r chi.Router) {
		r.Route("/auth", func(r chi.Router) {
			r.Post("/register", authHandler.Register)
			r.With(loginRateLimiter.Middleware).Post("/login", authHandler.Login)
			//			r.Post("/login", authHandler.Login)
			r.With(authRequired).Get("/me", authHandler.Me)
			r.With(refreshRateLimiter.Middleware).Post("/refresh", authHandler.Refresh)
		})

		r.Route("/events", func(r chi.Router) {
			r.With(authOptional).Get("/", eventHandler.List)
			r.With(authRequired, adminOnly).Post("/", eventHandler.Create)
			r.With(authRequired, adminOnly).Post("/import", importHandler.Upload)

			r.Route("/{id}", func(r chi.Router) {
				r.With(authOptional).Get("/", eventHandler.Get)
				r.With(authRequired, adminOnly).Put("/", eventHandler.Update)
				r.With(authRequired, adminOnly).Patch("/publish", eventHandler.Publish)
				r.With(authRequired, adminOnly).Patch("/cancel", eventHandler.Cancel)
			})
		})

		r.Route("/orders", func(r chi.Router) {
			r.Use(authRequired)
			r.With(customerOnly).Post("/", orderHandler.Create)
			r.Get("/", orderHandler.List)
			r.Route("/{id}", func(r chi.Router) {
				r.Get("/", orderHandler.Get)
				r.With(customerOnly).Post("/pay", orderHandler.Pay)
				r.With(customerOnly).Post("/cancel", orderHandler.Cancel)
			})
		})

		r.With(authRequired, adminOnly).Get("/audit-logs", auditHandler.List)
		r.With(authRequired, adminOnly).Get("/import-jobs/{id}", importHandler.Get)
		r.Route("/users/me", func(r chi.Router) {
			r.Use(authRequired, customerOnly) // berlaku untuk semua route di dalam blok ini
			r.Put("/", accountHandler.UpdateProfile)
			r.Patch("/password", accountHandler.ChangePassword)
			r.Delete("/", accountHandler.Delete)
		})

	})

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		expiryWorker.Run(ctx) // berjalan sampai Ctrl+C
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		importPool.Run(ctx)
	}()
	serverErr := make(chan error, 1)
	go func() {
		fmt.Println("Server berjalan di port " + cfg.Port)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case err := <-serverErr:
		stop()    // batalkan ctx supaya worker ikut berhenti
		wg.Wait() // tunggu worker benar-benar selesai
		return err
	case <-ctx.Done():
		fmt.Println("Server dimatikan...")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err = srv.Shutdown(shutdownCtx)
	wg.Wait() // tunggu batch yang sedang berjalan selesai (maks 20 detik)
	return err
}
