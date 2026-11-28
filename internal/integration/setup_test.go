package integration

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bellala2/TiketEvent/internal/database"
	"github.com/bellala2/TiketEvent/internal/handler"
	"github.com/bellala2/TiketEvent/internal/middleware"
	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/repository"
	"github.com/bellala2/TiketEvent/internal/service"
)

var (
	testDB *sql.DB
	bg     = context.Background()
)

func TestMain(m *testing.M) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		fmt.Println("TEST_DATABASE_URL kosong: integration test dilewati. Jalankan `make test-integration`.")
		os.Exit(m.Run())
	}

	// Pengaman: test ini MENGHAPUS seluruh schema. Jangan sampai kena database development.
	if !strings.Contains(strings.ToLower(url), "test") {
		fmt.Println("TEST_DATABASE_URL harus mengandung kata 'test' (misal .../ticketevent_test) supaya database asli tidak terhapus")
		os.Exit(1)
	}

	db, err := database.Connect(bg, url)
	if err != nil {
		fmt.Println("gagal konek database test:", err)
		os.Exit(1)
	}
	testDB = db

	if err := applyMigrations(db); err != nil {
		fmt.Println("gagal menjalankan migrasi:", err)
		os.Exit(1)
	}

	code := m.Run()
	_ = db.Close()
	os.Exit(code)
}

// applyMigrations memakai file migrations/*.up.sql YANG SAMA dengan aplikasi,
// jadi skema yang diuji identik dengan skema produksi (tidak ada migrasi khusus test).
func applyMigrations(db *sql.DB) error {
	if _, err := db.Exec(`DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		return fmt.Errorf("reset schema: %w", err)
	}
	files, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*.up.sql"))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("tidak ada file migrations/*.up.sql ditemukan")
	}
	sort.Strings(files)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		// Exec tanpa argumen memakai simple protocol di pgx, jadi beberapa statement dalam satu file aman.
		if _, err := db.Exec(string(b)); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
	}
	return nil
}

func requireDB(t *testing.T) {
	t.Helper()
	if testDB == nil {
		t.Skip("TEST_DATABASE_URL tidak di-set")
	}
}

// resetDB mengosongkan semua tabel supaya setiap test mulai dari keadaan bersih.
func resetDB(t *testing.T) {
	t.Helper()
	_, err := testDB.Exec(`TRUNCATE audit_logs, idempotency_keys, import_jobs, orders, events, users RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatalf("reset database: %v", err)
	}
}

// ---------- jam yang bisa dimajukan (aman dipakai banyak goroutine) ----------

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock { return &testClock{now: time.Now().UTC().Truncate(time.Second)} }

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// ---------- rangkaian repository -> service -> handler (sama seperti cmd/api/main.go) ----------

type stack struct {
	clock       *testClock
	tokens      *service.TokenManager
	orders      *service.OrderService
	events      *service.EventService
	expiry      *service.ExpiryService
	imports     *service.ImportService
	importQueue chan model.ImportTask
	router      http.Handler
}

func newStack(db *sql.DB, clk *testClock, queueSize int) *stack {
	tokens := service.NewTokenManager("secret-untuk-test-minimal-16-karakter", time.Hour, clk)

	eventRepo := repository.NewEventRepository(db)
	orderRepo := repository.NewOrderRepository(db)
	auditRepo := repository.NewAuditRepository(db)
	idemRepo := repository.NewIdempotencyRepository(db)
	importRepo := repository.NewImportJobRepository(db)
	txManager := repository.NewTxManager(db)

	eventSvc := service.NewEventService(eventRepo, orderRepo, auditRepo, txManager, clk)
	orderSvc := service.NewOrderService(orderRepo, eventRepo, auditRepo, idemRepo, txManager, clk)
	expirySvc := service.NewExpiryService(orderRepo, eventRepo, auditRepo, txManager, clk)
	queue := make(chan model.ImportTask, queueSize)
	importSvc := service.NewImportService(importRepo, eventSvc, queue, clk)
	auditSvc := service.NewAuditService(auditRepo)

	orderHandler := handler.NewOrderHandler(orderSvc)
	eventHandler := handler.NewEventHandler(eventSvc)
	importHandler := handler.NewImportHandler(importSvc)
	auditHandler := handler.NewAuditHandler(auditSvc)

	authRequired := middleware.Authenticate(tokens)
	adminOnly := middleware.RequireRole(model.RoleAdmin)
	customerOnly := middleware.RequireRole(model.RoleCustomer)

	r := chi.NewRouter()
	r.Route("/api/v1", func(r chi.Router) {
		r.Route("/events", func(r chi.Router) {
			r.With(authRequired, adminOnly).Post("/", eventHandler.Create)
			r.With(authRequired, adminOnly).Post("/import", importHandler.Upload)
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
	})

	return &stack{
		clock: clk, tokens: tokens, orders: orderSvc, events: eventSvc,
		expiry: expirySvc, imports: importSvc, importQueue: queue, router: r,
	}
}

// ---------- seed data lewat SQL langsung (cepat, tanpa bcrypt) ----------

func seedUser(t *testing.T, role string) string {
	t.Helper()
	id := uuid.NewString()
	_, err := testDB.Exec(
		`INSERT INTO users (id, name, email, password_hash, role) VALUES ($1, $2, $3, 'bukan-hash-asli', $4)`,
		id, "User "+id[:8], id+"@test.local", role)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return id
}

func seedUsers(t *testing.T, n int, role string) []string {
	t.Helper()
	ids := make([]string, n)
	for i := range ids {
		ids[i] = seedUser(t, role)
	}
	return ids
}

func seedEvent(t *testing.T, adminID string, quota, available int, status string, startAt time.Time) string {
	t.Helper()
	id := uuid.NewString()
	_, err := testDB.Exec(`
		INSERT INTO events (id, name, venue, start_at, end_at, price, quota, available, status, created_by)
		VALUES ($1, 'Event Test', 'Venue Test', $2, $3, 50000, $4, $5, $6, $7)`,
		id, startAt, startAt.Add(3*time.Hour), quota, available, status, adminID)
	if err != nil {
		t.Fatalf("seed event: %v", err)
	}
	return id
}

// ---------- pembantu pemeriksaan database ----------

func queryInt(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := testDB.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func eventAvailable(t *testing.T, eventID string) int {
	return queryInt(t, `SELECT available FROM events WHERE id = $1`, eventID)
}

func countOrders(t *testing.T, eventID string) int {
	return queryInt(t, `SELECT COUNT(*) FROM orders WHERE event_id = $1`, eventID)
}

func activeTickets(t *testing.T, userID, eventID string) int {
	return queryInt(t, `SELECT COALESCE(SUM(quantity), 0) FROM orders
		WHERE user_id = $1 AND event_id = $2 AND status IN ('pending','paid')`, userID, eventID)
}

func orderStatus(t *testing.T, orderID string) string {
	t.Helper()
	var s string
	if err := testDB.QueryRow(`SELECT status FROM orders WHERE id = $1`, orderID).Scan(&s); err != nil {
		t.Fatalf("order status: %v", err)
	}
	return s
}

func countAudit(t *testing.T, entityID, action, actorType string) int {
	return queryInt(t, `SELECT COUNT(*) FROM audit_logs
		WHERE entity_id = $1 AND action = $2 AND actor_type = $3`, entityID, action, actorType)
}

// ---------- pembantu konkurensi ----------

// runConcurrently menjalankan fn di n goroutine, semuanya DITAHAN dulu lalu dilepas
// bersamaan supaya benar-benar berebut (bukan berjalan satu per satu).
func runConcurrently(n int, fn func(i int)) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			<-start
			fn(i)
		}(i)
	}
	close(start)
	wg.Wait()
}

type createResult struct {
	order    *model.Order
	replayed bool
	err      error
}

func codeOf(err error) string {
	if ae, ok := err.(*service.AppError); ok {
		return ae.Code
	}
	return ""
}

// ---------- pembantu HTTP ----------

func doRequest(h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
