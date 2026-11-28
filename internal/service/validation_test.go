package service

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bellala2/TiketEvent/internal/model"
)

func TestValidateRegister(t *testing.T) {
	cases := []struct {
		name string
		req  model.RegisterRequest
		want []string
	}{
		{"valid", model.RegisterRequest{Name: "Budi Santoso", Email: "budi@example.com", Password: "Rahasia123"}, nil},
		{"nama terlalu pendek", model.RegisterRequest{Name: "ab", Email: "budi@example.com", Password: "Rahasia123"}, []string{"name"}},
		{"email tidak valid", model.RegisterRequest{Name: "Budi", Email: "bukan-email", Password: "Rahasia123"}, []string{"email"}},
		{"email berformat 'Nama <alamat>' ditolak", model.RegisterRequest{Name: "Budi", Email: "Budi <b@x.com>", Password: "Rahasia123"}, []string{"email"}},
		{"password terlalu pendek", model.RegisterRequest{Name: "Budi", Email: "b@x.com", Password: "abc1"}, []string{"password"}},
		{"password tanpa angka", model.RegisterRequest{Name: "Budi", Email: "b@x.com", Password: "hurufsajaa"}, []string{"password"}},
		{"password tanpa huruf", model.RegisterRequest{Name: "Budi", Email: "b@x.com", Password: "12345678"}, []string{"password"}},
		{"password lebih dari 72 byte", model.RegisterRequest{Name: "Budi", Email: "b@x.com", Password: strings.Repeat("a1", 37)}, []string{"password"}},
		{"semua salah", model.RegisterRequest{Name: "", Email: "", Password: ""}, []string{"email", "name", "password"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fieldsOf(validateRegister(tc.req)); !slices.Equal(got, tc.want) {
				t.Errorf("field salah = %v, seharusnya %v", got, tc.want)
			}
		})
	}
}

func TestPasswordProblem(t *testing.T) {
	cases := []struct {
		pw        string
		wantProbl bool
	}{
		{"Rahasia123", false}, {"abcdefg1", false}, {"abc", true}, {"hurufsajaa", true},
		{"12345678", true}, {strings.Repeat("a1", 36), false}, {strings.Repeat("a1", 37), true},
	}
	for _, tc := range cases {
		if got := passwordProblem(tc.pw) != ""; got != tc.wantProbl {
			t.Errorf("passwordProblem(%q) bermasalah = %v, seharusnya %v", tc.pw, got, tc.wantProbl)
		}
	}
}

func validEventRequest() model.EventRequest {
	return model.EventRequest{
		Name: "Golang Meetup", Description: "Meetup bulanan", Venue: "Aula",
		StartAt: "2030-12-20T12:00:00Z", EndAt: "2030-12-20T15:00:00Z", Price: "75000", Quota: 100,
	}
}

func TestValidateEventRequest(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(r *model.EventRequest)
		want   []string
	}{
		{"valid", func(r *model.EventRequest) {}, nil},
		{"harga dengan 2 desimal", func(r *model.EventRequest) { r.Price = "75000.50" }, nil},
		{"harga 0 (gratis)", func(r *model.EventRequest) { r.Price = "0" }, nil},
		{"nama 2 karakter", func(r *model.EventRequest) { r.Name = "ab" }, []string{"name"}},
		{"venue kosong", func(r *model.EventRequest) { r.Venue = "  " }, []string{"venue"}},
		{"deskripsi 2001 karakter", func(r *model.EventRequest) { r.Description = strings.Repeat("a", 2001) }, []string{"description"}},
		{"start_at bukan tanggal", func(r *model.EventRequest) { r.StartAt = "bukan-tanggal" }, []string{"start_at"}},
		{"end_at sebelum start_at", func(r *model.EventRequest) { r.EndAt = "2030-12-20T11:00:00Z" }, []string{"end_at"}},
		{"harga negatif", func(r *model.EventRequest) { r.Price = "-5" }, []string{"price"}},
		{"harga 3 desimal", func(r *model.EventRequest) { r.Price = "10.123" }, []string{"price"}},
		{"harga notasi ilmiah", func(r *model.EventRequest) { r.Price = "1e3" }, []string{"price"}},
		{"harga kosong", func(r *model.EventRequest) { r.Price = "" }, []string{"price"}},
		{"quota 0", func(r *model.EventRequest) { r.Quota = 0 }, []string{"quota"}},
		{"quota 10001", func(r *model.EventRequest) { r.Quota = 10001 }, []string{"quota"}},
		{"quota 10000 (batas atas)", func(r *model.EventRequest) { r.Quota = 10000 }, nil},
		{"beberapa salah sekaligus", func(r *model.EventRequest) { r.Name = ""; r.Quota = 0 }, []string{"name", "quota"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := validEventRequest()
			tc.mutate(&req)
			_, details := validateEventRequest(req)
			if got := fieldsOf(details); !slices.Equal(got, tc.want) {
				t.Errorf("field salah = %v, seharusnya %v", got, tc.want)
			}
		})
	}
}

func csvWithRows(n int) []byte {
	var b strings.Builder
	b.WriteString("name,description,venue,start_at,end_at,price,quota\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "Event %d,x,Aula,2030-01-01T00:00:00Z,2030-01-01T03:00:00Z,1000,10\n", i)
	}
	return []byte(b.String())
}

func TestCountDataRows(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want int
	}{
		{"kosong", nil, 0},
		{"hanya header", csvWithRows(0), 0},
		{"dua baris data", csvWithRows(2), 2},
		{"dengan BOM Excel", append([]byte("\xef\xbb\xbf"), csvWithRows(1)...), 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := countDataRows(tc.data); got != tc.want {
				t.Errorf("countDataRows = %d, seharusnya %d", got, tc.want)
			}
		})
	}
}

func TestValidateImportFile(t *testing.T) {
	cases := []struct {
		name     string
		fileName string
		data     []byte
		wantErr  bool
	}{
		{"valid", "events.csv", csvWithRows(3), false},
		{"ekstensi huruf besar", "EVENTS.CSV", csvWithRows(3), false},
		{"tepat 1000 baris", "events.csv", csvWithRows(1000), false},
		{"1001 baris", "events.csv", csvWithRows(1001), true},
		{"bukan csv", "events.txt", csvWithRows(3), true},
		{"file kosong", "events.csv", []byte("  \n"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateImportFile(tc.fileName, tc.data)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
			if err != nil && codeOf(err) != CodeValidation {
				t.Errorf("kode = %q, seharusnya VALIDATION_ERROR", codeOf(err))
			}
		})
	}
}

func TestValidHeader(t *testing.T) {
	cases := []struct {
		name   string
		header []string
		want   bool
	}{
		{"benar", []string{"name", "description", "venue", "start_at", "end_at", "price", "quota"}, true},
		{"huruf besar dan spasi ditoleransi", []string{" Name ", "DESCRIPTION", "venue", "start_at", "end_at", "price", "quota"}, true},
		{"kolom kurang", []string{"name", "description", "venue", "start_at", "end_at", "price"}, false},
		{"urutan tertukar", []string{"description", "name", "venue", "start_at", "end_at", "price", "quota"}, false},
		{"kolom berlebih", []string{"name", "description", "venue", "start_at", "end_at", "price", "quota", "x"}, false},
		{"nama kolom lain", []string{"nama", "deskripsi", "lokasi", "mulai", "selesai", "harga", "kuota"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := validHeader(tc.header); got != tc.want {
				t.Errorf("validHeader = %v, seharusnya %v", got, tc.want)
			}
		})
	}
}
