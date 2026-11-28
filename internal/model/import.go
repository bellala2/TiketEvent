package model

import "time"

const (
	ImportStatusQueued     = "queued"
	ImportStatusProcessing = "processing"
	ImportStatusCompleted  = "completed"
	ImportStatusFailed     = "failed"
)

var ImportColumns = []string{"name", "description", "venue", "start_at", "end_at", "price", "quota"}

type ImportRowError struct {
	Row     int    `json:"row"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

type ImportJob struct {
	ID          string           `json:"id"`
	FileName    string           `json:"file_name"`
	Status      string           `json:"status"`
	TotalRows   int              `json:"total_rows"`
	SuccessRows int              `json:"success_rows"`
	FailedRows  int              `json:"failed_rows"`
	Errors      []ImportRowError `json:"errors"`
	CreatedAt   time.Time        `json:"created_at"`
	StartedAt   *time.Time       `json:"started_at"`
	FinishedAt  *time.Time       `json:"finished_at"`
}

type ImportAccepted struct {
	JobID  string `json:"job_id"`
	Status string `json:"status"`
}

type ImportTask struct {
	JobID    string
	UserID   string
	FileName string
	Data     []byte
}
