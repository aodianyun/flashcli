package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/aodianyun/flashcli/go/internal/paths"
)

var (
	errInvalidTimeRange = errors.New("invalid time range")
	errRangeTooLarge    = errors.New("time range has too many buckets for the requested interval")
	errInvalidQuery     = errors.New("invalid query parameter")
)

// Task outcome values recorded per inference request:
//   - success: the downstream model returned a successful response
//   - rejected: the request was not submitted to a model (validation, routing,
//     admission, or starting failures)
//   - no_response: the request was submitted but no response came back
//   - failed: the request was submitted and the downstream model returned a failure
const (
	outcomeSuccess    = "success"
	outcomeRejected   = "rejected"
	outcomeNoResponse = "no_response"
	outcomeFailed     = "failed"
)

var outcomeLabels = map[string]string{
	outcomeSuccess:    "成功",
	outcomeRejected:   "未采用",
	outcomeNoResponse: "未回传",
	outcomeFailed:     "失败",
}

var outcomeOrder = []string{outcomeSuccess, outcomeRejected, outcomeNoResponse, outcomeFailed}

// outcomeExpr derives the task outcome for older rows that predate the outcome
// column; recorded rows use the stored value.
const outcomeExpr = `CASE
	WHEN outcome <> '' THEN outcome
	WHEN status >= 200 AND status < 400 THEN 'success'
	WHEN status IN (0, 499, 504) THEN 'no_response'
	WHEN status IN (400, 401, 403, 404, 405, 413, 422, 429, 503) THEN 'rejected'
	WHEN status >= 400 THEN 'failed'
	ELSE 'rejected'
END`

func inferOutcome(status int) string {
	switch {
	case status >= 200 && status < 400:
		return outcomeSuccess
	case status == 0 || status == 499 || status == 504:
		return outcomeNoResponse
	case status == 400 || status == 401 || status == 403 || status == 404 ||
		status == 405 || status == 413 || status == 422 || status == 429 || status == 503:
		return outcomeRejected
	case status >= 400:
		return outcomeFailed
	default:
		return outcomeRejected
	}
}

const analyticsSchema = `
CREATE TABLE IF NOT EXISTS request_records (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  request_id TEXT NOT NULL DEFAULT '',
  ts_ms INTEGER NOT NULL,
  app TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  category TEXT NOT NULL DEFAULT '',
  endpoint TEXT NOT NULL DEFAULT '',
  method TEXT NOT NULL DEFAULT '',
  status INTEGER NOT NULL DEFAULT 0,
  outcome TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  stream INTEGER NOT NULL DEFAULT 0,
  input_tokens INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0,
  total_tokens INTEGER NOT NULL DEFAULT 0,
  ttft_ms REAL NOT NULL DEFAULT 0,
  duration_ms REAL NOT NULL DEFAULT 0,
  output_tps REAL NOT NULL DEFAULT 0,
  queue_ms REAL NOT NULL DEFAULT 0,
  load_ms REAL NOT NULL DEFAULT 0,
  prefill_ms REAL,
  decode_ms REAL,
  cold_start INTEGER NOT NULL DEFAULT 0,
  model_switched INTEGER NOT NULL DEFAULT 0,
  device TEXT NOT NULL DEFAULT '',
  end_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_request_records_ts ON request_records(ts_ms);
CREATE INDEX IF NOT EXISTS idx_request_records_request_id ON request_records(request_id);
CREATE INDEX IF NOT EXISTS idx_request_records_model_ts ON request_records(model, ts_ms);
CREATE INDEX IF NOT EXISTS idx_request_records_app_ts ON request_records(app, ts_ms);
CREATE INDEX IF NOT EXISTS idx_request_records_category_ts ON request_records(category, ts_ms);
`

// RequestRecord is one completed inference gateway request stored in the local
// analytics database.
type RequestRecord struct {
	ID                    int64    `json:"id"`
	RequestID             string   `json:"request_id,omitempty"`
	Time                  string   `json:"time"`
	App                   string   `json:"app"`
	Model                 string   `json:"model"`
	Category              string   `json:"category"`
	Endpoint              string   `json:"endpoint"`
	Method                string   `json:"method"`
	Status                int      `json:"status"`
	Outcome               string   `json:"outcome"`
	Error                 string   `json:"error,omitempty"`
	Stream                bool     `json:"stream"`
	InputTokens           int64    `json:"input_tokens"`
	OutputTokens          int64    `json:"output_tokens"`
	TotalTokens           int64    `json:"total_tokens"`
	TTFTMs                float64  `json:"ttft_ms"`
	DurationMs            float64  `json:"duration_ms"`
	OutputTokensPerSecond float64  `json:"output_tokens_per_second"`
	QueueMs               float64  `json:"queue_ms"`
	LoadMs                float64  `json:"load_ms"`
	PrefillMs             *float64 `json:"prefill_ms"`
	DecodeMs              *float64 `json:"decode_ms"`
	ColdStart             bool     `json:"cold_start"`
	ModelSwitched         bool     `json:"model_switched"`
	Device                string   `json:"device"`
	EndReason             string   `json:"end_reason"`
}

// analyticsStore owns the single-machine SQLite request/token database.
type analyticsStore struct {
	db   *sql.DB
	path string
}

func openAnalyticsStore(path string) (*analyticsStore, error) {
	if path == "" {
		path = filepath.Join(paths.Home(), "flashserver", "analytics.db")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// One connection keeps PRAGMAs effective and avoids SQLITE_BUSY under
	// concurrent gateway completions. Queries are small and local.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	for _, pragma := range []string{
		"PRAGMA busy_timeout = 5000",
		"PRAGMA journal_mode = WAL",
		"PRAGMA synchronous = NORMAL",
	} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec(analyticsSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureAnalyticsColumns(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &analyticsStore{db: db, path: path}, nil
}

// ensureAnalyticsColumns adds columns introduced by later schema versions to
// databases created before them (outcome tracking and request phase timing).
func ensureAnalyticsColumns(db *sql.DB) error {
	rows, err := db.Query("PRAGMA table_info(request_records)")
	if err != nil {
		return err
	}
	existing := map[string]bool{}
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			rows.Close()
			return err
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	columns := []struct {
		name string
		def  string
	}{
		{"outcome", "TEXT NOT NULL DEFAULT ''"},
		{"queue_ms", "REAL NOT NULL DEFAULT 0"},
		{"load_ms", "REAL NOT NULL DEFAULT 0"},
		{"prefill_ms", "REAL"},
		{"decode_ms", "REAL"},
		{"cold_start", "INTEGER NOT NULL DEFAULT 0"},
		{"model_switched", "INTEGER NOT NULL DEFAULT 0"},
		{"device", "TEXT NOT NULL DEFAULT ''"},
		{"end_reason", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, col := range columns {
		if existing[col.name] {
			continue
		}
		if _, err := db.Exec("ALTER TABLE request_records ADD COLUMN " + col.name + " " + col.def); err != nil {
			return err
		}
	}
	return nil
}

func (a *analyticsStore) Close() error {
	if a == nil || a.db == nil {
		return nil
	}
	return a.db.Close()
}

func (a *analyticsStore) Record(ctx context.Context, rec RequestRecord, ts time.Time) error {
	if a == nil || a.db == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	stream, coldStart, switched := 0, 0, 0
	if rec.Stream {
		stream = 1
	}
	if rec.ColdStart {
		coldStart = 1
	}
	if rec.ModelSwitched {
		switched = 1
	}
	var prefill, decode any
	if rec.PrefillMs != nil {
		prefill = *rec.PrefillMs
	}
	if rec.DecodeMs != nil {
		decode = *rec.DecodeMs
	}
	_, err := a.db.ExecContext(ctx, `INSERT INTO request_records
		(request_id, ts_ms, app, model, category, endpoint, method, status, outcome, error, stream,
		 input_tokens, output_tokens, total_tokens, ttft_ms, duration_ms, output_tps,
		 queue_ms, load_ms, prefill_ms, decode_ms, cold_start, model_switched, device, end_reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.RequestID, ts.UnixMilli(), rec.App, rec.Model, rec.Category, rec.Endpoint, rec.Method,
		rec.Status, rec.Outcome, rec.Error, stream, rec.InputTokens, rec.OutputTokens, rec.TotalTokens,
		rec.TTFTMs, rec.DurationMs, rec.OutputTokensPerSecond,
		rec.QueueMs, rec.LoadMs, prefill, decode, coldStart, switched, rec.Device, rec.EndReason)
	return err
}

// analyticsRange is a resolved [From, To] window.
type analyticsRange struct {
	From  time.Time
	To    time.Time
	Label string
}

func parseAnalyticsRange(q url.Values, now time.Time) (analyticsRange, error) {
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)
	label := strings.ToLower(strings.TrimSpace(q.Get("range")))
	if label == "" {
		label = "today"
	}
	var from, to time.Time
	switch label {
	case "today":
		from = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		to = now
	case "1h":
		from, to = now.Add(-time.Hour), now
	case "6h":
		from, to = now.Add(-6*time.Hour), now
	case "24h":
		from, to = now.Add(-24*time.Hour), now
	case "7d":
		from, to = now.Add(-7*24*time.Hour), now
	case "30d":
		from, to = now.Add(-30*24*time.Hour), now
	case "all":
		from, to = time.Unix(0, 0), now
	default:
		return analyticsRange{}, fmt.Errorf("%w: unknown range %q", errInvalidTimeRange, label)
	}
	fromRaw := strings.TrimSpace(q.Get("from"))
	toRaw := strings.TrimSpace(q.Get("to"))
	if fromRaw != "" || toRaw != "" {
		label = "custom"
	}
	if fromRaw != "" {
		t, err := parseTimeParam(fromRaw, loc)
		if err != nil {
			return analyticsRange{}, fmt.Errorf("%w: from: %v", errInvalidTimeRange, err)
		}
		from = t
	}
	if toRaw != "" {
		t, err := parseTimeParam(toRaw, loc)
		if err != nil {
			return analyticsRange{}, fmt.Errorf("%w: to: %v", errInvalidTimeRange, err)
		}
		to = t
	}
	if to.Before(from) {
		return analyticsRange{}, fmt.Errorf("%w: to must not be before from", errInvalidTimeRange)
	}
	return analyticsRange{From: from, To: to, Label: label}, nil
}

func parseTimeParam(raw string, loc *time.Location) (time.Time, error) {
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if n > 1e12 || n < -1e12 {
			return time.UnixMilli(n).In(loc), nil
		}
		return time.Unix(n, 0).In(loc), nil
	}
	layouts := []struct {
		layout string
		local  bool
	}{
		{time.RFC3339Nano, false},
		{time.RFC3339, false},
		{"2006-01-02T15:04:05", true},
		{"2006-01-02T15:04", true},
		{"2006-01-02", true},
	}
	for _, l := range layouts {
		var (
			t   time.Time
			err error
		)
		if l.local {
			t, err = time.ParseInLocation(l.layout, raw, loc)
		} else {
			t, err = time.Parse(l.layout, raw)
		}
		if err == nil {
			return t.In(loc), nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse time %q", raw)
}

func formatAnalyticsTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func round3(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*1000) / 1000
}

// UsageSummary is the aggregate response of GET /api/v1/metrics/summary:
// all-time token totals plus current-day request, token, speed, and TTFT
// figures.
type UsageSummary struct {
	TotalInputTokens                 int64   `json:"total_input_tokens"`
	TotalOutputTokens                int64   `json:"total_output_tokens"`
	TotalTokens                      int64   `json:"total_tokens"`
	TodayRequests                    int64   `json:"today_requests"`
	TodaySuccessRequests             int64   `json:"today_success_requests"`
	TodayErrorRequests               int64   `json:"today_error_requests"`
	TodayInputTokens                 int64   `json:"today_input_tokens"`
	TodayOutputTokens                int64   `json:"today_output_tokens"`
	TodayTotalTokens                 int64   `json:"today_total_tokens"`
	TodayAvgTTFTMs                   float64 `json:"today_avg_ttft_ms"`
	TodayLatestTTFTMs                float64 `json:"today_latest_ttft_ms"`
	TodayAvgOutputTokensPerSecond    float64 `json:"today_avg_output_tokens_per_second"`
	TodayLatestOutputTokensPerSecond float64 `json:"today_latest_output_tokens_per_second"`
}

func (a *analyticsStore) Summary(ctx context.Context, now time.Time) (UsageSummary, error) {
	var out UsageSummary
	if a == nil || a.db == nil {
		return out, nil
	}
	if err := a.db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(input_tokens), 0),
		COALESCE(SUM(output_tokens), 0),
		COALESCE(SUM(total_tokens), 0)
		FROM request_records`).Scan(&out.TotalInputTokens, &out.TotalOutputTokens, &out.TotalTokens); err != nil {
		return out, err
	}

	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	fromMs, toMs := today.UnixMilli(), now.UnixMilli()
	if err := a.db.QueryRowContext(ctx, `SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN status >= 200 AND status < 400 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(input_tokens), 0),
		COALESCE(SUM(output_tokens), 0),
		COALESCE(SUM(total_tokens), 0),
		COALESCE(AVG(CASE WHEN ttft_ms > 0 THEN ttft_ms END), 0),
		COALESCE(AVG(CASE WHEN output_tps > 0 THEN output_tps END), 0)
		FROM request_records WHERE ts_ms >= ? AND ts_ms <= ?`,
		fromMs, toMs).Scan(&out.TodayRequests, &out.TodaySuccessRequests, &out.TodayInputTokens,
		&out.TodayOutputTokens, &out.TodayTotalTokens, &out.TodayAvgTTFTMs,
		&out.TodayAvgOutputTokensPerSecond); err != nil {
		return out, err
	}
	out.TodayErrorRequests = out.TodayRequests - out.TodaySuccessRequests
	out.TodayAvgTTFTMs = round3(out.TodayAvgTTFTMs)
	out.TodayAvgOutputTokensPerSecond = round3(out.TodayAvgOutputTokensPerSecond)

	latest, err := a.latestMetric(ctx, "ttft_ms", fromMs, toMs)
	if err != nil {
		return out, err
	}
	out.TodayLatestTTFTMs = round3(latest)
	latest, err = a.latestMetric(ctx, "output_tps", fromMs, toMs)
	if err != nil {
		return out, err
	}
	out.TodayLatestOutputTokensPerSecond = round3(latest)
	return out, nil
}

func (a *analyticsStore) latestMetric(ctx context.Context, column string, fromMs, toMs int64) (float64, error) {
	// column is a fixed internal identifier, never request input.
	query := `SELECT ` + column + ` FROM request_records
		WHERE ts_ms >= ? AND ts_ms <= ? AND ` + column + ` > 0
		ORDER BY ts_ms DESC, id DESC LIMIT 1`
	var value float64
	err := a.db.QueryRowContext(ctx, query, fromMs, toMs).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return value, nil
}

// TrendPoint is one bucket in GET /api/v1/metrics/timeseries.
type TrendPoint struct {
	Time                  string  `json:"time"`
	Requests              int64   `json:"requests"`
	InputTokens           int64   `json:"input_tokens"`
	OutputTokens          int64   `json:"output_tokens"`
	TotalTokens           int64   `json:"total_tokens"`
	AvgTTFTMs             float64 `json:"avg_ttft_ms"`
	OutputTokensPerSecond float64 `json:"output_tokens_per_second"`
}

func normalizeInterval(interval string, from, to time.Time) (string, error) {
	interval = strings.ToLower(strings.TrimSpace(interval))
	if interval == "" || interval == "auto" {
		d := to.Sub(from)
		switch {
		case d <= 2*time.Hour:
			return "minute", nil
		case d <= 48*time.Hour:
			return "hour", nil
		default:
			return "day", nil
		}
	}
	switch interval {
	case "minute", "hour", "day":
		return interval, nil
	default:
		return "", fmt.Errorf("%w: interval must be minute, hour, or day", errInvalidTimeRange)
	}
}

func bucketStart(t time.Time, interval string, loc *time.Location) time.Time {
	t = t.In(loc)
	switch interval {
	case "minute":
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, loc)
	case "hour":
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, loc)
	default:
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	}
}

func nextBucket(t time.Time, interval string) time.Time {
	switch interval {
	case "minute":
		return t.Add(time.Minute)
	case "hour":
		return t.Add(time.Hour)
	default:
		return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
	}
}

type trendBucket struct {
	requests int64
	input    int64
	output   int64
	total    int64
	ttftSum  float64
	ttftN    int64
	tpsSum   float64
	tpsN     int64
}

func (a *analyticsStore) Timeseries(ctx context.Context, r analyticsRange, interval string, now time.Time) ([]TrendPoint, string, error) {
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	interval, err := normalizeInterval(interval, r.From, r.To)
	if err != nil {
		return nil, "", err
	}
	from, to := r.From, r.To
	if a == nil || a.db == nil {
		return []TrendPoint{}, interval, nil
	}
	if from.UnixMilli() <= 0 {
		var minTS sql.NullInt64
		if err := a.db.QueryRowContext(ctx, `SELECT MIN(ts_ms) FROM request_records`).Scan(&minTS); err != nil {
			return nil, "", err
		}
		if !minTS.Valid {
			return []TrendPoint{}, interval, nil
		}
		from = time.UnixMilli(minTS.Int64).In(loc)
		if from.After(to) {
			from = to
		}
	}
	start := bucketStart(from, interval, loc)
	end := bucketStart(to, interval, loc)
	count := int64(0)
	for t := start; !t.After(end); t = nextBucket(t, interval) {
		count++
		if count > 5000 {
			return nil, interval, errRangeTooLarge
		}
	}
	rows, err := a.db.QueryContext(ctx, `SELECT ts_ms, input_tokens, output_tokens, total_tokens, ttft_ms, output_tps
		FROM request_records WHERE ts_ms >= ? AND ts_ms <= ? ORDER BY ts_ms`,
		from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	buckets := map[int64]*trendBucket{}
	for rows.Next() {
		var (
			tsMS                 int64
			input, output, total int64
			ttftMS, tps          float64
		)
		if err := rows.Scan(&tsMS, &input, &output, &total, &ttftMS, &tps); err != nil {
			return nil, "", err
		}
		key := bucketStart(time.UnixMilli(tsMS).In(loc), interval, loc).UnixMilli()
		b := buckets[key]
		if b == nil {
			b = &trendBucket{}
			buckets[key] = b
		}
		b.requests++
		b.input += input
		b.output += output
		b.total += total
		if ttftMS > 0 {
			b.ttftSum += ttftMS
			b.ttftN++
		}
		if tps > 0 {
			b.tpsSum += tps
			b.tpsN++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	points := make([]TrendPoint, 0, count)
	for t := start; !t.After(end); t = nextBucket(t, interval) {
		pt := TrendPoint{Time: formatAnalyticsTime(t)}
		if b := buckets[t.UnixMilli()]; b != nil {
			pt.Requests = b.requests
			pt.InputTokens = b.input
			pt.OutputTokens = b.output
			pt.TotalTokens = b.total
			if b.ttftN > 0 {
				pt.AvgTTFTMs = round3(b.ttftSum / float64(b.ttftN))
			}
			if b.tpsN > 0 {
				pt.OutputTokensPerSecond = round3(b.tpsSum / float64(b.tpsN))
			}
		}
		points = append(points, pt)
	}
	return points, interval, nil
}

// AppUsage is one application row in GET /api/v1/metrics/apps.
type AppUsage struct {
	App          string  `json:"app"`
	Requests     int64   `json:"requests"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	TotalTokens  int64   `json:"total_tokens"`
	RequestShare float64 `json:"request_share"`
	TokenShare   float64 `json:"token_share"`
	Share        float64 `json:"share"`
}

// AppUsageResponse is the payload of GET /api/v1/metrics/apps.
type AppUsageResponse struct {
	From             string     `json:"from"`
	To               string     `json:"to"`
	Range            string     `json:"range"`
	TodayTotalTokens int64      `json:"today_total_tokens"`
	TotalRequests    int64      `json:"total_requests"`
	TotalTokens      int64      `json:"total_tokens"`
	Apps             []AppUsage `json:"apps"`
}

func (a *analyticsStore) Apps(ctx context.Context, r analyticsRange, now time.Time) (AppUsageResponse, error) {
	out := AppUsageResponse{
		From:  formatAnalyticsTime(r.From),
		To:    formatAnalyticsTime(r.To),
		Range: r.Label,
		Apps:  []AppUsage{},
	}
	if a == nil || a.db == nil {
		return out, nil
	}
	rows, err := a.db.QueryContext(ctx, `SELECT COALESCE(NULLIF(app, ''), 'unknown') AS app_name,
		COUNT(*), COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0), COALESCE(SUM(total_tokens), 0)
		FROM request_records WHERE ts_ms >= ? AND ts_ms <= ?
		GROUP BY app_name ORDER BY SUM(total_tokens) DESC, COUNT(*) DESC, app_name ASC`,
		r.From.UnixMilli(), r.To.UnixMilli())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item AppUsage
		if err := rows.Scan(&item.App, &item.Requests, &item.InputTokens, &item.OutputTokens, &item.TotalTokens); err != nil {
			return out, err
		}
		out.Apps = append(out.Apps, item)
		out.TotalRequests += item.Requests
		out.TotalTokens += item.TotalTokens
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	for i := range out.Apps {
		if out.TotalRequests > 0 {
			out.Apps[i].RequestShare = round3(float64(out.Apps[i].Requests) / float64(out.TotalRequests))
		}
		if out.TotalTokens > 0 {
			out.Apps[i].TokenShare = round3(float64(out.Apps[i].TotalTokens) / float64(out.TotalTokens))
			out.Apps[i].Share = out.Apps[i].TokenShare
		} else {
			out.Apps[i].Share = out.Apps[i].RequestShare
		}
	}
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	if err := a.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(total_tokens), 0) FROM request_records
		WHERE ts_ms >= ? AND ts_ms <= ?`, today.UnixMilli(), now.UnixMilli()).Scan(&out.TodayTotalTokens); err != nil {
		return out, err
	}
	return out, nil
}

// CategoryUsage is one request category row in GET /api/v1/metrics/categories.
type CategoryUsage struct {
	Category     string  `json:"category"`
	Requests     int64   `json:"requests"`
	Tasks        int64   `json:"tasks"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	TotalTokens  int64   `json:"total_tokens"`
	RequestShare float64 `json:"request_share"`
	TokenShare   float64 `json:"token_share"`
	Share        float64 `json:"share"`
}

// CategoryUsageResponse is the payload of GET /api/v1/metrics/categories.
type CategoryUsageResponse struct {
	From          string          `json:"from"`
	To            string          `json:"to"`
	Range         string          `json:"range"`
	TotalRequests int64           `json:"total_requests"`
	TotalTokens   int64           `json:"total_tokens"`
	Categories    []CategoryUsage `json:"categories"`
}

func (a *analyticsStore) Categories(ctx context.Context, r analyticsRange) (CategoryUsageResponse, error) {
	out := CategoryUsageResponse{
		From:       formatAnalyticsTime(r.From),
		To:         formatAnalyticsTime(r.To),
		Range:      r.Label,
		Categories: []CategoryUsage{},
	}
	if a == nil || a.db == nil {
		return out, nil
	}
	rows, err := a.db.QueryContext(ctx, `SELECT COALESCE(NULLIF(category, ''), 'other') AS category_name,
		COUNT(*), COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0), COALESCE(SUM(total_tokens), 0)
		FROM request_records WHERE ts_ms >= ? AND ts_ms <= ?
		GROUP BY category_name ORDER BY COUNT(*) DESC, SUM(total_tokens) DESC, category_name ASC`,
		r.From.UnixMilli(), r.To.UnixMilli())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item CategoryUsage
		if err := rows.Scan(&item.Category, &item.Requests, &item.InputTokens, &item.OutputTokens, &item.TotalTokens); err != nil {
			return out, err
		}
		item.Tasks = item.Requests
		out.Categories = append(out.Categories, item)
		out.TotalRequests += item.Requests
		out.TotalTokens += item.TotalTokens
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	for i := range out.Categories {
		if out.TotalRequests > 0 {
			out.Categories[i].RequestShare = round3(float64(out.Categories[i].Requests) / float64(out.TotalRequests))
		}
		if out.TotalTokens > 0 {
			out.Categories[i].TokenShare = round3(float64(out.Categories[i].TotalTokens) / float64(out.TotalTokens))
			out.Categories[i].Share = out.Categories[i].RequestShare
		} else {
			out.Categories[i].Share = out.Categories[i].RequestShare
		}
	}
	return out, nil
}

// TaskOutcomeItem is one task-result bucket in GET /api/v1/metrics/outcomes.
type TaskOutcomeItem struct {
	Outcome       string  `json:"outcome"`
	Label         string  `json:"label"`
	Requests      int64   `json:"requests"`
	Share         float64 `json:"share"`
	AvgDurationMs float64 `json:"avg_duration_ms"`
}

// TaskOutcomeResponse is the payload of GET /api/v1/metrics/outcomes.
type TaskOutcomeResponse struct {
	From          string            `json:"from"`
	To            string            `json:"to"`
	Range         string            `json:"range"`
	TotalRequests int64             `json:"total_requests"`
	AvgDurationMs float64           `json:"avg_duration_ms"`
	Outcomes      []TaskOutcomeItem `json:"outcomes"`
}

// Outcomes aggregates task results by outcome (success, rejected/no-response,
// downstream failure) in the requested time range.
func (a *analyticsStore) Outcomes(ctx context.Context, r analyticsRange) (TaskOutcomeResponse, error) {
	out := TaskOutcomeResponse{
		From:     formatAnalyticsTime(r.From),
		To:       formatAnalyticsTime(r.To),
		Range:    r.Label,
		Outcomes: make([]TaskOutcomeItem, 0, len(outcomeOrder)),
	}
	counts := map[string]int64{}
	durations := map[string]float64{}
	if a != nil && a.db != nil {
		rows, err := a.db.QueryContext(ctx, `SELECT `+outcomeExpr+` AS outcome,
			COUNT(*), COALESCE(SUM(duration_ms), 0)
			FROM request_records WHERE ts_ms >= ? AND ts_ms <= ?
			GROUP BY outcome`, r.From.UnixMilli(), r.To.UnixMilli())
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var (
				outcome string
				count   int64
				elapsed float64
			)
			if err := rows.Scan(&outcome, &count, &elapsed); err != nil {
				rows.Close()
				return out, err
			}
			counts[outcome] += count
			durations[outcome] += elapsed
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return out, err
		}
		rows.Close()
		if err := a.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(duration_ms), 0)
			FROM request_records WHERE ts_ms >= ? AND ts_ms <= ?`,
			r.From.UnixMilli(), r.To.UnixMilli()).Scan(&out.TotalRequests, &out.AvgDurationMs); err != nil {
			return out, err
		}
	}
	if out.TotalRequests > 0 {
		// AvgDurationMs currently holds the summed duration; divide below.
		out.AvgDurationMs = round3(out.AvgDurationMs / float64(out.TotalRequests))
	} else {
		out.AvgDurationMs = 0
	}
	for _, outcome := range outcomeOrder {
		count := counts[outcome]
		item := TaskOutcomeItem{
			Outcome:  outcome,
			Label:    outcomeLabels[outcome],
			Requests: count,
		}
		if out.TotalRequests > 0 {
			item.Share = round3(float64(count) / float64(out.TotalRequests))
		}
		if count > 0 {
			item.AvgDurationMs = round3(durations[outcome] / float64(count))
		}
		out.Outcomes = append(out.Outcomes, item)
	}
	return out, nil
}

// RequestListResponse is the payload of GET /api/v1/requests.
type RequestListResponse struct {
	Total    int64           `json:"total"`
	Limit    int             `json:"limit"`
	Offset   int             `json:"offset"`
	From     string          `json:"from,omitempty"`
	To       string          `json:"to,omitempty"`
	Requests []RequestRecord `json:"requests"`
}

type requestFilter struct {
	From      *time.Time
	To        *time.Time
	App       string
	Model     string
	Category  string
	Status    string
	RequestID string
	Limit     int
	Offset    int
}

func (a *analyticsStore) ListRequests(ctx context.Context, f requestFilter) (RequestListResponse, error) {
	out := RequestListResponse{
		Limit:    f.Limit,
		Offset:   f.Offset,
		Requests: []RequestRecord{},
	}
	if f.From != nil {
		out.From = formatAnalyticsTime(*f.From)
	}
	if f.To != nil {
		out.To = formatAnalyticsTime(*f.To)
	}
	if a == nil || a.db == nil {
		return out, nil
	}
	var clauses []string
	var args []any
	if f.From != nil {
		clauses = append(clauses, "ts_ms >= ?")
		args = append(args, f.From.UnixMilli())
	}
	if f.To != nil {
		clauses = append(clauses, "ts_ms <= ?")
		args = append(args, f.To.UnixMilli())
	}
	if f.App != "" {
		clauses = append(clauses, "COALESCE(NULLIF(app, ''), 'unknown') = ?")
		args = append(args, f.App)
	}
	if f.Model != "" {
		clauses = append(clauses, "model = ?")
		args = append(args, f.Model)
	}
	if f.RequestID != "" {
		clauses = append(clauses, "request_id = ?")
		args = append(args, f.RequestID)
	}
	if f.Category != "" {
		clauses = append(clauses, "COALESCE(NULLIF(category, ''), 'other') = ?")
		args = append(args, f.Category)
	}
	switch strings.ToLower(strings.TrimSpace(f.Status)) {
	case "":
	case "success", "ok":
		clauses = append(clauses, "status >= 200 AND status < 400")
	case "error", "failed":
		clauses = append(clauses, "(status < 200 OR status >= 400)")
	default:
		code, err := strconv.Atoi(strings.TrimSpace(f.Status))
		if err != nil {
			return out, fmt.Errorf("%w: status must be success, error, or an HTTP status code", errInvalidQuery)
		}
		clauses = append(clauses, "status = ?")
		args = append(args, code)
	}
	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}
	if err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM request_records"+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	query := `SELECT id, request_id, ts_ms, app, model, category, endpoint, method, status, outcome, error, stream,
		input_tokens, output_tokens, total_tokens, ttft_ms, duration_ms, output_tps,
		queue_ms, load_ms, prefill_ms, decode_ms, cold_start, model_switched, device, end_reason
		FROM request_records` + where + ` ORDER BY ts_ms DESC, id DESC LIMIT ? OFFSET ?`
	queryArgs := append(append([]any{}, args...), f.Limit, f.Offset)
	rows, err := a.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			rec                 RequestRecord
			tsMS                int64
			stream              int
			coldStart, switched int
			app                 string
			category            string
			prefill, decode     sql.NullFloat64
		)
		if err := rows.Scan(&rec.ID, &rec.RequestID, &tsMS, &app, &rec.Model, &category, &rec.Endpoint,
			&rec.Method, &rec.Status, &rec.Outcome, &rec.Error, &stream, &rec.InputTokens, &rec.OutputTokens,
			&rec.TotalTokens, &rec.TTFTMs, &rec.DurationMs, &rec.OutputTokensPerSecond,
			&rec.QueueMs, &rec.LoadMs, &prefill, &decode, &coldStart, &switched,
			&rec.Device, &rec.EndReason); err != nil {
			return out, err
		}
		if app == "" {
			app = "unknown"
		}
		if category == "" {
			category = "other"
		}
		rec.App = app
		rec.Category = category
		if rec.Outcome == "" {
			rec.Outcome = inferOutcome(rec.Status)
		}
		rec.Time = formatAnalyticsTime(time.UnixMilli(tsMS).In(time.Local))
		rec.Stream = stream != 0
		rec.ColdStart = coldStart != 0
		rec.ModelSwitched = switched != 0
		if prefill.Valid {
			v := round3(prefill.Float64)
			rec.PrefillMs = &v
		}
		if decode.Valid {
			v := round3(decode.Float64)
			rec.DecodeMs = &v
		}
		rec.TTFTMs = round3(rec.TTFTMs)
		rec.DurationMs = round3(rec.DurationMs)
		rec.OutputTokensPerSecond = round3(rec.OutputTokensPerSecond)
		rec.QueueMs = round3(rec.QueueMs)
		rec.LoadMs = round3(rec.LoadMs)
		out.Requests = append(out.Requests, rec)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, nil
}

// RecentModelSpeeds returns the latest output speed per model for running-model
// displays: the 5-minute average when available, else the latest non-zero
// sample from the last 24 hours.
func (a *analyticsStore) RecentModelSpeeds(ctx context.Context, now time.Time) map[string]float64 {
	out := map[string]float64{}
	if a == nil || a.db == nil {
		return out
	}
	recent := now.Add(-5 * time.Minute).UnixMilli()
	rows, err := a.db.QueryContext(ctx, `SELECT model, AVG(output_tps) FROM request_records
		WHERE ts_ms >= ? AND output_tps > 0 AND model <> '' GROUP BY model`, recent)
	if err == nil {
		for rows.Next() {
			var model string
			var speed float64
			if rows.Scan(&model, &speed) == nil {
				out[model] = round3(speed)
			}
		}
		_ = rows.Close()
	}
	dayAgo := now.Add(-24 * time.Hour).UnixMilli()
	rows, err = a.db.QueryContext(ctx, `SELECT model, output_tps FROM request_records
		WHERE id IN (
			SELECT MAX(id) FROM request_records
			WHERE ts_ms >= ? AND output_tps > 0 AND model <> ''
			GROUP BY model
		)`, dayAgo)
	if err == nil {
		for rows.Next() {
			var model string
			var speed float64
			if rows.Scan(&model, &speed) == nil {
				if _, ok := out[model]; !ok {
					out[model] = round3(speed)
				}
			}
		}
		_ = rows.Close()
	}
	return out
}
