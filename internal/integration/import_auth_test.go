package integration

import (
	"context"
	"net/http"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/worker"
)

// startImportPool menjalankan worker pool import sampai test selesai.
func startImportPool(t *testing.T, s *stack, workers int) {
	t.Helper()
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	pool := worker.NewImportPool(s.importQueue, s.imports, workers)
	go func() {
		pool.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Log("worker pool import tidak berhenti dalam 10 detik")
		}
	})
}

func waitJob(t *testing.T, s *stack, jobID string) *model.ImportJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		job, err := s.imports.Get(bg, jobID)
		if err != nil {
			t.Fatalf("get job: %v", err)
		}
		if job.Status == model.ImportStatusCompleted || job.Status == model.ImportStatusFailed {
			return job
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("job %s tidak selesai dalam 10 detik", jobID)
	return nil
}

func TestImport_MixedFile(t *testing.T) {
	requireDB(t)
	resetDB(t)

	s := newStack(testDB, newTestClock(), 10)
	startImportPool(t, s, 2)
	admin := seedUser(t, model.RoleAdmin)

	data, err := os.ReadFile("../../testdata/events_with_errors.csv")
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := s.imports.Submit(bg, admin, "events_with_errors.csv", data)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if accepted.Status != model.ImportStatusQueued {
		t.Errorf("status awal = %s, seharusnya queued", accepted.Status)
	}

	job := waitJob(t, s, accepted.JobID)
	if job.Status != model.ImportStatusCompleted {
		t.Fatalf("status job = %s, seharusnya completed", job.Status)
	}
	if job.TotalRows != 5 || job.SuccessRows != 3 || job.FailedRows != 2 {
		t.Errorf("total/success/failed = %d/%d/%d, seharusnya 5/3/2", job.TotalRows, job.SuccessRows, job.FailedRows)
	}

	rows := []int{}
	for _, e := range job.Errors {
		rows = append(rows, e.Row)
	}
	sort.Ints(rows)
	if len(rows) != 2 || rows[0] != 2 || rows[1] != 4 {
		t.Errorf("baris error = %v, seharusnya [2 4]", rows)
	}

	if got := queryInt(t, `SELECT COUNT(*) FROM events WHERE status = 'draft'`); got != 3 {
		t.Errorf("event draft di database = %d, seharusnya 3", got)
	}
}

// Header salah -> seluruh job failed, tidak ada event yang dibuat.
func TestImport_BadHeaderFailsJob(t *testing.T) {
	requireDB(t)
	resetDB(t)

	s := newStack(testDB, newTestClock(), 10)
	startImportPool(t, s, 2)
	admin := seedUser(t, model.RoleAdmin)

	data := []byte("nama,deskripsi,lokasi,mulai,selesai,harga,kuota\n" +
		"Golang Meetup,Contoh,Aula,2099-01-10T02:00:00Z,2099-01-10T05:00:00Z,50000,80\n")
	accepted, err := s.imports.Submit(bg, admin, "events_bad_header.csv", data)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	job := waitJob(t, s, accepted.JobID)
	if job.Status != model.ImportStatusFailed {
		t.Errorf("status job = %s, seharusnya failed", job.Status)
	}
	if got := queryInt(t, `SELECT COUNT(*) FROM events`); got != 0 {
		t.Errorf("event di database = %d, seharusnya 0", got)
	}
}

// Antrean penuh -> SERVICE_UNAVAILABLE (tanpa worker yang berjalan, antrean berkapasitas 1 langsung penuh).
func TestImport_QueueFull(t *testing.T) {
	requireDB(t)
	resetDB(t)

	s := newStack(testDB, newTestClock(), 1)
	admin := seedUser(t, model.RoleAdmin)
	data, err := os.ReadFile("../../testdata/events_with_errors.csv")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.imports.Submit(bg, admin, "a.csv", data); err != nil {
		t.Fatalf("submit pertama: %v", err)
	}
	_, err = s.imports.Submit(bg, admin, "b.csv", data)
	if codeOf(err) != "SERVICE_UNAVAILABLE" {
		t.Errorf("submit kedua: %v, seharusnya SERVICE_UNAVAILABLE", err)
	}
}

// (g) Otorisasi: customer tidak bisa membaca order customer lain dan tidak bisa memanggil endpoint admin.
func TestAuthorization(t *testing.T) {
	requireDB(t)
	resetDB(t)

	s := newStack(testDB, newTestClock(), 10)
	adminID := seedUser(t, model.RoleAdmin)
	customerA := seedUser(t, model.RoleCustomer)
	customerB := seedUser(t, model.RoleCustomer)
	eventID := seedEvent(t, adminID, 10, 10, model.EventStatusPublished, s.clock.Now().Add(thirtyDays))

	order, _, err := s.orders.Create(bg, customerA, "k", model.CreateOrderRequest{EventID: eventID, Quantity: 1})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}

	tokenOf := func(id, role string) string {
		tok, err := s.tokens.Generate(id, role)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	tokA := tokenOf(customerA, model.RoleCustomer)
	tokB := tokenOf(customerB, model.RoleCustomer)
	tokAdmin := tokenOf(adminID, model.RoleAdmin)
	orderPath := "/api/v1/orders/" + order.ID

	cases := []struct {
		name   string
		method string
		path   string
		token  string
		want   int
	}{
		{"tanpa token", http.MethodGet, orderPath, "", http.StatusUnauthorized},
		{"token rusak", http.MethodGet, orderPath, "bukan.token.valid", http.StatusUnauthorized},
		{"pemilik membaca order sendiri", http.MethodGet, orderPath, tokA, http.StatusOK},
		{"customer lain membaca order orang -> 404, bukan 403", http.MethodGet, orderPath, tokB, http.StatusNotFound},
		{"admin membaca semua order", http.MethodGet, orderPath, tokAdmin, http.StatusOK},
		{"customer lain bayar order orang -> 404", http.MethodPost, orderPath + "/pay", tokB, http.StatusNotFound},
		{"customer lain batalkan order orang -> 404", http.MethodPost, orderPath + "/cancel", tokB, http.StatusNotFound},
		{"customer buat event -> 403", http.MethodPost, "/api/v1/events", tokA, http.StatusForbidden},
		{"customer import event -> 403", http.MethodPost, "/api/v1/events/import", tokA, http.StatusForbidden},
		{"customer lihat audit log -> 403", http.MethodGet, "/api/v1/audit-logs", tokA, http.StatusForbidden},
		{"customer lihat import job -> 403", http.MethodGet, "/api/v1/import-jobs/" + eventID, tokA, http.StatusForbidden},
		{"admin buat order -> 403", http.MethodPost, "/api/v1/orders", tokAdmin, http.StatusForbidden},
		{"admin lihat audit log -> 200", http.MethodGet, "/api/v1/audit-logs", tokAdmin, http.StatusOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := doRequest(s.router, c.method, c.path, c.token)
			if rec.Code != c.want {
				t.Errorf("%s %s -> %d, seharusnya %d. body: %s", c.method, c.path, rec.Code, c.want, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, seharusnya application/json", ct)
			}
		})
	}

	// status order milik A tidak boleh berubah gara-gara percobaan B di atas
	if got := orderStatus(t, order.ID); got != model.OrderStatusPending {
		t.Errorf("status order = %s, seharusnya tetap pending", got)
	}
}
