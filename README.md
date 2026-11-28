# TicketEvent

REST API penjualan tiket event (Go + PostgreSQL). Admin membuat dan menerbitkan event dengan kuota terbatas, customer memesan tiket lalu membayar dalam 15 menit.

## 1. Menjalankan aplikasi dari nol

Prasyarat: Go (sesuai `go.mod`), Docker.

```bash
cp .env.example .env          # lalu ubah JWT_SECRET (min. 16 karakter), ADMIN_EMAIL, ADMIN_PASSWORD
                              # (user/password PostgreSQL default: postgres/postgres, bisa diganti lewat POSTGRES_USER/POSTGRES_PASSWORD di .env)
make db-up                    # PostgreSQL 15 di localhost:5432
make migrate-up               # menjalankan migrations/*.up.sql
make run                      # server di http://localhost:8000
```

Akun admin dibuat otomatis (seed) saat aplikasi start, memakai `ADMIN_EMAIL` dan `ADMIN_PASSWORD` dari `.env`. Register lewat API selalu menghasilkan role `customer`.

Environment variable: `DATABASE_URL`, `JWT_SECRET`, `ADMIN_EMAIL`, `ADMIN_PASSWORD`, `PORT` (default 8000), `IMPORT_WORKERS` (default 4), `IMPORT_QUEUE_SIZE` (default 10).

## 2. Migrasi dan test

```bash
make migrate-up      # naik
make migrate-down    # turun 1 langkah
make test            # go test -race ./...  (integration test di-skip kalau TEST_DATABASE_URL kosong)
make test-integration# PostgreSQL sungguhan di port 5433 (docker compose, service db_test)
make check           # gofmt + go vet + integration test
```

Integration test memakai file `migrations/*.up.sql` yang sama dengan aplikasi (dijalankan oleh `TestMain`), bukan skema terpisah. Database test dikosongkan di awal run dan di antara test, jadi nama database wajib mengandung kata `test`.

## 3. Contoh request alur lengkap

Koleksi Postman ada di `postman_collection/postman_collection.json`. Alur dengan curl:

```bash
BASE=http://localhost:8000/api/v1

# 1. login admin
ADMIN=$(curl -s $BASE/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"admin@example.com","password":"ganti-password"}' | jq -r .data.access_token)

# 2. buat event (draft)
EVENT=$(curl -s $BASE/events -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  -d '{"name":"Golang Meetup","venue":"Aula","start_at":"2027-12-20T12:00:00Z","end_at":"2027-12-20T15:00:00Z","price":75000,"quota":100}' | jq -r .data.id)

# 3. publish
curl -s -X PATCH $BASE/events/$EVENT/publish -H "Authorization: Bearer $ADMIN"

# 4. register + login customer
curl -s $BASE/auth/register -H 'Content-Type: application/json' \
  -d '{"name":"Budi Santoso","email":"budi@example.com","password":"Rahasia123"}'
CUST=$(curl -s $BASE/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"budi@example.com","password":"Rahasia123"}' | jq -r .data.access_token)

# 5. order (wajib Idempotency-Key)
ORDER=$(curl -s $BASE/orders -H "Authorization: Bearer $CUST" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: kunci-001' -d "{\"event_id\":\"$EVENT\",\"quantity\":2}" | jq -r .data.id)

# 6. bayar
curl -s -X POST $BASE/orders/$ORDER/pay -H "Authorization: Bearer $CUST"
```

## 4. Strategi konkurensi

**Overselling.** `ReserveTickets` mengurangi stok dengan satu perintah atomik:
`UPDATE events SET available = available - $qty WHERE id = $1 AND status = 'published' AND start_at > $now AND available >= $qty`.
Syarat dicek di `WHERE` pada saat yang sama dengan pengurangannya. Kalau dua request berebut tiket terakhir, PostgreSQL mengunci baris, request kedua menilai ulang `available >= $qty` setelah yang pertama commit, lalu tidak mendapat baris (`INSUFFICIENT_QUOTA`). Constraint `CHECK (available >= 0 AND available <= quota)` adalah pengaman terakhir.

**Batas 5 tiket per customer.** Di awal transaksi order, baris `users` milik customer dikunci (`SELECT ... FOR UPDATE`, `LockCustomer`). Request bersamaan dari customer yang sama jadi berurutan, sehingga hitungan `ActiveTickets` (pending + paid) selalu terbaru sebelum order dibuat. Kalau melebihi 5, transaksi di-rollback, termasuk pengurangan stok.

**Pay vs expire.** Keduanya mengunci baris order (`FOR UPDATE`) lalu memeriksa ulang status di dalam lock. Yang masuk lebih dulu menang, yang kedua melihat status sudah berubah (pay -> `INVALID_STATE`, expire -> order dilewati). Pengembalian stok hanya terjadi di jalur yang benar-benar mengubah status ke `expired`/`cancelled`, jadi kuota kembali tepat satu kali.

**Worker expiry lebih dari satu instance.** `LockExpired` memakai `FOR UPDATE OF o SKIP LOCKED`: order yang sedang dikunci worker lain dilewati, bukan ditunggu. Order diproses terurut per event dan id untuk mengurangi risiko deadlock. `TxManager.WithTx` mengulang transaksi (maks 3 kali) kalau PostgreSQL membatalkan karena deadlock (40P01) atau konflik serialisasi (40001).

**Audit log** ditulis di transaksi yang sama dengan perubahan datanya (helper `WithTx` di layer service).

## 5. Idempotency dan worker pool import

**Idempotency.** `POST /orders` wajib memakai header `Idempotency-Key`. Request mencoba "mengklaim" key (primary key `(user_id, key)`):
- Berhasil mengklaim -> order dibuat, response sukses (201) disimpan bersama hash body request.
- Key sudah ada, hash sama, response sudah tersimpan -> response pertama dikembalikan apa adanya + header `Idempotent-Replayed: true`.
- Key sudah ada, hash sama, response belum tersimpan (request pertama masih jalan) -> `409 REQUEST_IN_PROGRESS`.
- Key sudah ada, hash beda -> `422 IDEMPOTENCY_KEY_REUSED`.
- Request yang gagal: klaim dilepas lagi, jadi bisa dicoba ulang dengan key yang sama.

**Worker pool import.** Upload CSV langsung dijawab `202 Accepted` dengan `job_id`. Task dimasukkan ke channel berkapasitas terbatas (`IMPORT_QUEUE_SIZE`); kalau penuh, langsung `503 SERVICE_UNAVAILABLE` (tanpa menunggu). `IMPORT_WORKERS` goroutine mengambil task dari channel. Baris valid menjadi event `draft`, baris tidak valid dicatat di `errors` (dengan nomor baris) dan tidak menghentikan baris lain. Saat shutdown, job yang sedang berjalan diberi waktu maksimal 30 detik; saat start, job `queued`/`processing` yang tersisa ditandai `failed`.

## 6. Asumsi, keputusan desain, dan bagian yang belum selesai

**Asumsi dan keputusan desain**
- Pembayaran disimulasikan: `POST /orders/{id}/pay` langsung mengubah status menjadi `paid` (tanpa payment gateway).
- Order `expired` hanya diubah oleh worker (tiap 30 detik, maks. 100 order per batch). Selama belum diproses worker, order yang lewat `expires_at` tetap tidak bisa dibayar: `Pay` memeriksa `expires_at` sendiri.
- Hanya customer yang boleh membuat, membayar, dan membatalkan order; admin hanya boleh melihat (sesuai tabel hak akses di brief).
- Event `draft`/`cancelled` dianggap tidak ada (404) bagi publik dan customer, termasuk saat membuat order.
- Idempotency-Key dibatasi per user (primary key `(user_id, key)`). Data key lebih dari 24 jam boleh dihapus, tetapi belum ada job pembersihnya.
- Rate limit login disimpan di memori per instance (5 percobaan per menit per IP). Kalau dijalankan lebih dari satu instance, hitungannya tidak dibagi.
- Endpoint tambahan di luar brief: `PUT /users/me`, `PATCH /users/me/password`, `DELETE /users/me` (khusus customer). Akun yang masih punya order tidak bisa dihapus (foreign key).
- Dokumentasi interaktif: `GET /swagger/` (membaca `openapi.yaml`).

**Bonus**
- Selesai: rate limiting login, structured logging (`log/slog` + request ID), dokumentasi OpenAPI/Swagger, pipeline CI (gofmt, vet, test dengan PostgreSQL, golangci-lint).
- Belum dikerjakan: cache Redis untuk `GET /events` dan `GET /events/{id}`, serta refresh token (`POST /auth/refresh`).

**Keterbatasan yang diketahui**
- Idempotency key yang "tergantung" (proses mati tepat setelah klaim, sebelum selesai) akan terus menjawab `409 REQUEST_IN_PROGRESS` sampai datanya dibersihkan.
- Worker expiry memproses batch dengan batas waktu 20 detik per putaran; backlog sangat besar diselesaikan bertahap pada putaran berikutnya.
