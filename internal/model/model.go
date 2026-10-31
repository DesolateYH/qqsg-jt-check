package model

import "time"

type Record struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	OCRText        string `json:"ocr_text"`
	ScreenshotPath string `json:"screenshot_path"`
	Count          int    `json:"count"`
	// BatchID identifies the capture run this record came from: every row
	// recognized by one click shares the same value. Format: YYYYMMDD + the
	// run's sequence number within that day, e.g. "202607091", "202607092".
	BatchID   string    `json:"batch_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type ListQuery struct {
	Page         int
	PageSize     int
	SortBy       string
	Order        string
	Name         string
	Fuzzy        bool
	UnchangedDay int
}

type ListResult struct {
	Total   int      `json:"total"`
	Page    int      `json:"page"`
	PerPage int      `json:"per_page"`
	Items   []Record `json:"items"`
}

type TimelinePoint struct {
	Time  time.Time `json:"time"`
	Count int       `json:"count"`
}

type TimelineResult struct {
	Name   string          `json:"name"`
	Series []TimelinePoint `json:"series"`
	Items  []Record        `json:"items"`
}

type PersonSummary struct {
	Name            string    `json:"name"`
	CurrentBatch    string    `json:"current_batch"`
	PreviousBatch   string    `json:"previous_batch"`
	NoChange        bool      `json:"no_change"`
	UnchangedStreak int       `json:"unchanged_streak"`
	ChangeCount     int       `json:"change_count"`
	LastUpdated     time.Time `json:"last_updated"`
	BatchTotal      int       `json:"batch_total"`
}

type PersonListResult struct {
	Total int             `json:"total"`
	Items []PersonSummary `json:"items"`
}

type PersonBatch struct {
	ID         string    `json:"id"`
	OCRText    string    `json:"ocr_text"`
	Count      int       `json:"count"`
	BatchID    string    `json:"batch_id,omitempty"`
	Screenshot string    `json:"screenshot_path"`
	UpdatedAt  time.Time `json:"updated_at"`
	CreatedAt  time.Time `json:"created_at"`
}

type PersonBatchResult struct {
	Name  string        `json:"name"`
	Items []PersonBatch `json:"items"`
}

type APIResponse struct {
	Code int         `json:"code"`
	Msg  string      `json:"msg"`
	Data interface{} `json:"data,omitempty"`
}

type OCRResult struct {
	Name    string    `json:"name"`
	OCRText string    `json:"ocr_text"`
	Engine  string    `json:"engine,omitempty"`
	Items   []OCRItem `json:"items,omitempty"`
}

type OCRItem struct {
	Text       string      `json:"text"`
	Confidence float64     `json:"confidence"`
	Box        [][]float64 `json:"box"`
}

type NameAlias struct {
	AliasName      string    `json:"alias_name"`
	NormalizedName string    `json:"normalized_name"`
	CanonicalName  string    `json:"canonical_name"`
	HitCount       int       `json:"hit_count"`
	LastScore      float64   `json:"last_score"`
	// Source records where an alias came from (e.g. "manual_correction" for
	// online auto-reflow) so the offline CLI can roll back learned aliases.
	Source    string    `json:"source,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type MergeAudit struct {
	ID             string    `json:"id"`
	CandidateName  string    `json:"candidate_name"`
	NormalizedName string    `json:"normalized_name"`
	MatchedName    string    `json:"matched_name"`
	Score          float64   `json:"score"`
	Decision       string    `json:"decision"`
	Reason         string    `json:"reason"`
	CreatedAt      time.Time `json:"created_at"`
}

type PersistedData struct {
	Records     []Record     `json:"records"`
	Aliases     []NameAlias  `json:"aliases,omitempty"`
	MergeAudits []MergeAudit `json:"merge_audits,omitempty"`
	Leaves      []Leave      `json:"leaves,omitempty"`
}
