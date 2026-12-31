package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	analyticsBodyLimit = 4 << 20
	analyticsLineLimit = 1 << 20
)

type analyticsContextKey struct{}

func analyticsTrackerFrom(r *http.Request) *requestTracker {
	if r == nil {
		return nil
	}
	t, _ := r.Context().Value(analyticsContextKey{}).(*requestTracker)
	return t
}

// requestTracker captures one inference gateway request for the local
// analytics database. It is created by withAnalytics and finished when the
// handler returns.
type requestTracker struct {
	mu               sync.Mutex
	start            time.Time
	requestID        string
	app              string
	category         string
	categoryOverride bool
	model            string
	endpoint         string
	method           string
	stream           bool
	status           int
	outcome          string
	submitted        bool
	errorText        string
	inputTokens      int64
	outputTokens     int64
	totalTokens      int64
	usageTps         float64
	usageTTFT        float64
	firstByte        time.Time
	submittedAt      time.Time
	contentType      string
	sse              bool
	sseBuf           []byte
	bodyBuf          bytes.Buffer
	bodyOverflow     bool
	contentASCII     int64
	contentCJK       int64
	hijacked         bool
	finished         bool
	queueMs          float64
	loadMs           float64
	coldStart        bool
	modelSwitched    bool
	device           string
	endReason        string
}

func (s *Server) withAnalytics(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if reqID == "" {
			reqID = newGatewayRequestID()
			r.Header.Set("X-Request-Id", reqID)
		}
		// The response header always carries the host request id so a client
		// can correlate its own timing with /api/v1/requests. Upstream headers
		// with the same name are ignored by copyGatewayHeaders.
		w.Header().Set("X-Request-Id", reqID)
		tracker := newRequestTracker(r)
		ctx := withSchedulerRequestID(context.WithValue(r.Context(), analyticsContextKey{}, tracker), reqID)
		aw := &analyticsResponseWriter{ResponseWriter: w, tracker: tracker}
		defer tracker.finish(s, r.Context())
		next(aw, r.WithContext(ctx))
	}
}

func newRequestTracker(r *http.Request) *requestTracker {
	category := categoryForPath(r.URL.Path)
	override := false
	if raw := normalizeCategory(r.Header.Get("X-Flashcli-Category")); raw != "" {
		category = raw
		override = true
	}
	return &requestTracker{
		start:            time.Now(),
		requestID:        strings.TrimSpace(r.Header.Get("X-Request-Id")),
		app:              appFromRequest(r),
		category:         category,
		categoryOverride: override,
		endpoint:         r.URL.Path,
		method:           r.Method,
	}
}

func (t *requestTracker) setModel(model string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if strings.TrimSpace(model) != "" {
		t.model = strings.TrimSpace(model)
	}
	t.mu.Unlock()
}

func (t *requestTracker) setRequestID(id string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if strings.TrimSpace(id) != "" {
		t.requestID = strings.TrimSpace(id)
	}
	t.mu.Unlock()
}

func (t *requestTracker) setStream(stream bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if stream {
		t.stream = true
	}
	t.mu.Unlock()
}

// markSubmitted records that the request is being forwarded to a model
// endpoint. Failures before this point are classified as rejected.
func (t *requestTracker) markSubmitted() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.submitted = true
	if t.submittedAt.IsZero() {
		t.submittedAt = time.Now()
	}
	t.mu.Unlock()
}

// setAcquireTrace records scheduler placement/load timing for the request.
func (t *requestTracker) setAcquireTrace(trace AcquireTrace) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.queueMs = trace.QueueMs
	t.loadMs = trace.LoadMs
	if trace.ColdStart {
		t.coldStart = true
	}
	if trace.ModelSwitched {
		t.modelSwitched = true
	}
	if len(trace.Devices) > 0 {
		t.device = strings.Join(trace.Devices, ",")
	}
	t.mu.Unlock()
}

func (t *requestTracker) setDevice(device string) {
	if t == nil || strings.TrimSpace(device) == "" {
		return
	}
	t.mu.Lock()
	t.device = strings.TrimSpace(device)
	t.mu.Unlock()
}

func (t *requestTracker) setEndReason(reason string) {
	if t == nil || reason == "" {
		return
	}
	t.mu.Lock()
	t.endReason = reason
	t.mu.Unlock()
}

func (t *requestTracker) setOutcome(outcome string) {
	if t == nil || outcome == "" {
		return
	}
	t.mu.Lock()
	t.outcome = outcome
	t.mu.Unlock()
}

func (t *requestTracker) refineCategoryFromBody(body []byte) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.categoryOverride {
		return
	}
	switch t.endpoint {
	case "/v1/chat/completions", "/v1/completions", "/v1/messages", "/v1/responses":
		if looksLikeCodingRequest(body) {
			t.category = "coding"
		} else {
			t.category = "qa"
		}
	}
}

func appFromRequest(r *http.Request) string {
	if raw := sanitizeLabel(r.Header.Get("X-Flashcli-App"), 64); raw != "" {
		return raw
	}
	ua := strings.TrimSpace(r.Header.Get("User-Agent"))
	if ua != "" {
		if i := strings.IndexAny(ua, "/ "); i > 0 {
			ua = ua[:i]
		}
		if label := sanitizeLabel(ua, 64); label != "" {
			return label
		}
	}
	return "unknown"
}

func sanitizeLabel(raw string, maxRunes int) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	n := 0
	for _, r := range raw {
		if unicode.IsControl(r) {
			continue
		}
		if n >= maxRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

func normalizeCategory(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		case r == ' ' || r == '/':
			b.WriteByte('_')
		}
		if b.Len() >= 32 {
			break
		}
	}
	return b.String()
}

func categoryForPath(path string) string {
	switch path {
	case "/v1/chat/completions", "/v1/completions", "/v1/messages", "/v1/responses":
		return "qa"
	case "/v1/messages/count_tokens":
		return "other"
	case "/v1/embeddings":
		return "embedding"
	case "/v1/moderations":
		return "moderation"
	case "/v1/audio/speech":
		return "tts"
	case "/v1/audio/transcriptions":
		return "asr"
	case "/v1/audio/translations":
		return "translation"
	case "/v1/realtime":
		return "realtime"
	}
	switch {
	case strings.HasPrefix(path, "/v1/images"):
		return "image"
	case path == "/v1/videos" || strings.HasPrefix(path, "/v1/videos/"):
		return "video"
	case path == "/v1/audios" || strings.HasPrefix(path, "/v1/audios/"):
		return "audio"
	case path == "/v1/music" || strings.HasPrefix(path, "/v1/music/"):
		return "music"
	}
	lower := strings.ToLower(path)
	switch {
	case strings.Contains(lower, "ocr"):
		return "ocr"
	case strings.Contains(lower, "speech"), strings.Contains(lower, "tts"):
		return "tts"
	case strings.Contains(lower, "transcri"), strings.Contains(lower, "asr"):
		return "asr"
	case strings.Contains(lower, "audio"):
		return "audio"
	case strings.Contains(lower, "video"):
		return "video"
	case strings.Contains(lower, "image"):
		return "image"
	default:
		return "other"
	}
}

// looksLikeCodingRequest is a best-effort classification of chat-style
// requests. Clients that need an exact category can send X-Flashcli-Category.
func looksLikeCodingRequest(body []byte) bool {
	if len(body) > 64<<10 {
		body = body[:64<<10]
	}
	text := strings.ToLower(string(body))
	for _, marker := range []string{
		"```", "def ", "function ", "class ", "import ", "from ", "const ", "let ", "var ",
		"func ", "package ", "public ", "private ", "#include", "select ", "insert into ",
		"create table", "=>", "#!/", "代码", "编程", "函数", "报错", "异常栈", "bug",
		"compile", "debug", "refactor", "unit test", "pytest", "unittest", "typescript",
		"javascript", "golang", "python", "rust ", "java ", "sql ", "html", "css",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

type analyticsResponseWriter struct {
	http.ResponseWriter
	tracker *requestTracker
}

func (w *analyticsResponseWriter) WriteHeader(code int) {
	t := w.tracker
	t.mu.Lock()
	if t.status == 0 {
		t.status = code
	}
	if t.contentType == "" {
		t.contentType = w.Header().Get("Content-Type")
		t.sse = strings.Contains(strings.ToLower(t.contentType), "text/event-stream")
	}
	t.mu.Unlock()
	w.ResponseWriter.WriteHeader(code)
}

func (w *analyticsResponseWriter) Write(p []byte) (int, error) {
	t := w.tracker
	now := time.Now()
	t.mu.Lock()
	if t.status == 0 {
		t.status = http.StatusOK
	}
	if t.contentType == "" {
		t.contentType = w.Header().Get("Content-Type")
		t.sse = strings.Contains(strings.ToLower(t.contentType), "text/event-stream")
	}
	if t.firstByte.IsZero() {
		t.firstByte = now
	}
	t.observeLocked(p)
	t.mu.Unlock()
	return w.ResponseWriter.Write(p)
}

func (w *analyticsResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *analyticsResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *analyticsResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	conn, rw, err := h.Hijack()
	if err == nil {
		t := w.tracker
		t.mu.Lock()
		t.hijacked = true
		if t.status == 0 {
			t.status = http.StatusSwitchingProtocols
		}
		t.mu.Unlock()
	}
	return conn, rw, err
}

func (t *requestTracker) observeLocked(p []byte) {
	if t.sse {
		t.sseBuf = append(t.sseBuf, p...)
		for {
			idx := bytes.IndexByte(t.sseBuf, '\n')
			if idx < 0 {
				break
			}
			line := strings.TrimSuffix(string(t.sseBuf[:idx]), "\r")
			t.sseBuf = t.sseBuf[idx+1:]
			t.observeSSELineLocked(line)
		}
		if len(t.sseBuf) > analyticsLineLimit {
			t.sseBuf = t.sseBuf[:0]
		}
		return
	}
	if !looksJSONContentType(t.contentType) || t.bodyOverflow {
		return
	}
	if t.bodyBuf.Len()+len(p) > analyticsBodyLimit {
		t.bodyOverflow = true
		t.bodyBuf.Reset()
		return
	}
	_, _ = t.bodyBuf.Write(p)
}

func looksJSONContentType(contentType string) bool {
	ct := strings.ToLower(contentType)
	return strings.Contains(ct, "application/json") || strings.Contains(ct, "+json")
}

func (t *requestTracker) observeSSELineLocked(line string) {
	if !strings.HasPrefix(line, "data:") {
		return
	}
	payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if payload == "" || payload == "[DONE]" {
		return
	}
	var v any
	if err := json.Unmarshal([]byte(payload), &v); err != nil {
		return
	}
	t.mergeJSONLocked(v)
}

func (t *requestTracker) mergeJSONLocked(v any) {
	if usage, ok := extractUsage(v); ok {
		if usage.input > t.inputTokens {
			t.inputTokens = usage.input
		}
		if usage.output > t.outputTokens {
			t.outputTokens = usage.output
		}
		if usage.total > t.totalTokens {
			t.totalTokens = usage.total
		}
		if usage.tps > 0 {
			t.usageTps = usage.tps
		}
		if usage.ttft > 0 && t.usageTTFT == 0 {
			t.usageTTFT = usage.ttft
		}
	}
	countContent(v, &t.contentASCII, &t.contentCJK)
	if msg := extractErrorFromValue(v); msg != "" && t.errorText == "" {
		t.errorText = msg
	}
}

type usageValues struct {
	input  int64
	output int64
	total  int64
	tps    float64
	ttft   float64
}

func mergeUsage(dst, src usageValues) usageValues {
	if src.input > dst.input {
		dst.input = src.input
	}
	if src.output > dst.output {
		dst.output = src.output
	}
	if src.total > dst.total {
		dst.total = src.total
	}
	if src.tps > 0 {
		dst.tps = src.tps
	}
	if src.ttft > 0 && dst.ttft == 0 {
		dst.ttft = src.ttft
	}
	if sum := dst.input + dst.output; sum > dst.total {
		dst.total = sum
	}
	return dst
}

func extractUsage(v any) (usageValues, bool) {
	switch x := v.(type) {
	case map[string]any:
		var out usageValues
		ok := false
		if raw, found := x["usage"]; found {
			if m, isMap := raw.(map[string]any); isMap {
				if u, uok := parseUsageMap(m); uok {
					out = mergeUsage(out, u)
					ok = true
				}
			}
		}
		for key, child := range x {
			if key == "usage" {
				continue
			}
			if u, uok := extractUsage(child); uok {
				out = mergeUsage(out, u)
				ok = true
			}
		}
		return out, ok
	case []any:
		var out usageValues
		ok := false
		for _, item := range x {
			if u, uok := extractUsage(item); uok {
				out = mergeUsage(out, u)
				ok = true
			}
		}
		return out, ok
	default:
		return usageValues{}, false
	}
}

func parseUsageMap(m map[string]any) (usageValues, bool) {
	getInt := func(keys ...string) int64 {
		for _, key := range keys {
			if raw, ok := m[key]; ok {
				if n, ok := toInt64(raw); ok && n > 0 {
					return n
				}
			}
		}
		return 0
	}
	getFloat := func(keys ...string) float64 {
		for _, key := range keys {
			if raw, ok := m[key]; ok {
				if n, ok := toFloat64(raw); ok && n > 0 {
					return n
				}
			}
		}
		return 0
	}
	u := usageValues{
		input:  getInt("prompt_tokens", "input_tokens"),
		output: getInt("completion_tokens", "output_tokens"),
		total:  getInt("total_tokens"),
		tps:    getFloat("tok_per_s", "decode_tok_per_s", "e2e_tok_per_s"),
		ttft:   getFloat("ttft_ms", "first_delta_ms", "prefill_ms"),
	}
	if u.total == 0 {
		u.total = u.input + u.output
	}
	if u.input == 0 && u.output == 0 && u.total == 0 && u.tps == 0 && u.ttft == 0 {
		return usageValues{}, false
	}
	return u, true
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i, err == nil
	default:
		return 0, false
	}
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func addContentString(s string, ascii, cjk *int64) {
	for _, r := range s {
		if r > 0x2E80 {
			*cjk++
		} else {
			*ascii++
		}
	}
}

// countContent accumulates generated text for a fallback output-token estimate
// when an upstream omits usage.
func countContent(v any, ascii, cjk *int64) {
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	if choices, ok := m["choices"].([]any); ok {
		for _, raw := range choices {
			choice, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if delta, ok := choice["delta"].(map[string]any); ok {
				addContentString(asString(delta["content"]), ascii, cjk)
				addContentString(asString(delta["reasoning_content"]), ascii, cjk)
			}
			if message, ok := choice["message"].(map[string]any); ok {
				addContentString(asString(message["content"]), ascii, cjk)
			}
			addContentString(asString(choice["text"]), ascii, cjk)
		}
	}
	if delta, ok := m["delta"].(map[string]any); ok {
		addContentString(asString(delta["text"]), ascii, cjk)
		addContentString(asString(delta["thinking"]), ascii, cjk)
	} else if delta, ok := m["delta"].(string); ok {
		addContentString(delta, ascii, cjk)
	}
}

func estimateOutputTokens(ascii, cjk int64) int64 {
	if ascii <= 0 && cjk <= 0 {
		return 0
	}
	return int64(math.Ceil(float64(ascii)/4.0 + float64(cjk)))
}

func extractErrorFromBody(blob []byte) string {
	var v any
	if err := json.Unmarshal(blob, &v); err != nil {
		text := strings.TrimSpace(string(blob))
		if len(text) > 512 {
			text = text[:512]
		}
		return text
	}
	return extractErrorFromValue(v)
}

func extractErrorFromValue(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	raw, found := m["error"]
	if !found || raw == nil {
		return ""
	}
	var msg string
	switch e := raw.(type) {
	case string:
		msg = e
	case map[string]any:
		if s, ok := e["message"].(string); ok {
			msg = s
		} else if s, ok := e["type"].(string); ok {
			msg = s
		}
	}
	if len(msg) > 512 {
		msg = msg[:512]
	}
	return msg
}

func (t *requestTracker) finish(s *Server, ctx context.Context) {
	end := time.Now()
	t.mu.Lock()
	if t.finished {
		t.mu.Unlock()
		return
	}
	t.finished = true
	if t.sse && len(t.sseBuf) > 0 {
		t.observeSSELineLocked(strings.TrimSuffix(string(t.sseBuf), "\r"))
		t.sseBuf = nil
	}
	if !t.sse && t.bodyBuf.Len() > 0 && looksJSONContentType(t.contentType) {
		var v any
		if json.Unmarshal(t.bodyBuf.Bytes(), &v) == nil {
			t.mergeJSONLocked(v)
		}
	}
	if t.status == 0 {
		if ctx != nil && ctx.Err() != nil {
			t.status = 499
		} else {
			t.status = http.StatusOK
		}
	}
	if t.errorText == "" && (t.status >= 400 || t.status == 0) && t.bodyBuf.Len() > 0 {
		t.errorText = extractErrorFromBody(t.bodyBuf.Bytes())
	}
	if t.outputTokens == 0 && t.totalTokens == 0 {
		if est := estimateOutputTokens(t.contentASCII, t.contentCJK); est > 0 {
			t.outputTokens = est
		}
	}
	if t.totalTokens == 0 {
		t.totalTokens = t.inputTokens + t.outputTokens
	}
	if sum := t.inputTokens + t.outputTokens; sum > t.totalTokens {
		t.totalTokens = sum
	}
	durationMS := float64(end.Sub(t.start).Microseconds()) / 1000.0
	ttftMS := 0.0
	if !t.firstByte.IsZero() {
		ttftMS = float64(t.firstByte.Sub(t.start).Microseconds()) / 1000.0
	}
	if !t.stream && t.usageTTFT > 0 {
		ttftMS = t.usageTTFT
	} else if ttftMS == 0 && t.usageTTFT > 0 {
		ttftMS = t.usageTTFT
	}
	tps := 0.0
	if t.outputTokens > 0 && durationMS > 0 {
		gen := durationMS - ttftMS
		if gen <= 0 {
			gen = durationMS
		}
		// A sub-10ms decode window cannot produce a meaningful rate (and would
		// report absurd values for one-token responses); fall back to upstream
		// telemetry when available.
		if gen >= 10 || t.usageTps == 0 {
			tps = float64(t.outputTokens) / (gen / 1000.0)
		}
	}
	if tps <= 0 {
		tps = t.usageTps
	}
	outcome := t.outcome
	if outcome == "" {
		switch {
		case t.status >= 200 && t.status < 400:
			outcome = outcomeSuccess
		case t.submitted:
			outcome = outcomeNoResponse
		default:
			outcome = outcomeRejected
		}
	}
	isStream := t.stream || t.sse
	// prefill_ms is the time from forwarding the request upstream to the first
	// model token. Streaming measures it directly; non-streaming has no
	// intermediate byte, so it is only known when the upstream reports ttft.
	var prefillPtr *float64
	if isStream && !t.submittedAt.IsZero() && !t.firstByte.IsZero() {
		v := round3(float64(t.firstByte.Sub(t.submittedAt).Microseconds()) / 1000.0)
		if v < 0 {
			v = 0
		}
		prefillPtr = &v
	} else if t.usageTTFT > 0 {
		v := round3(t.usageTTFT)
		prefillPtr = &v
	}
	// decode_ms is observable only on a stream: from the first emitted token to
	// the end of the response.
	var decodePtr *float64
	if isStream && !t.firstByte.IsZero() && !end.Before(t.firstByte) {
		v := round3(float64(end.Sub(t.firstByte).Microseconds()) / 1000.0)
		decodePtr = &v
	}
	endReason := t.endReason
	if endReason == "" {
		switch {
		case outcome == outcomeSuccess && ctx != nil && ctx.Err() != nil:
			endReason = "client_closed"
		case outcome == outcomeSuccess:
			endReason = "completed"
		case t.status == 499:
			endReason = "client_closed"
		case t.status == 504:
			endReason = "upstream_timeout"
		case outcome == outcomeNoResponse:
			endReason = "no_response"
		case outcome == outcomeFailed:
			endReason = "upstream_error"
		default:
			endReason = "rejected"
		}
	}
	rec := RequestRecord{
		RequestID:             t.requestID,
		App:                   t.app,
		Model:                 t.model,
		Category:              t.category,
		Endpoint:              t.endpoint,
		Method:                t.method,
		Status:                t.status,
		Outcome:               outcome,
		Error:                 t.errorText,
		Stream:                isStream,
		InputTokens:           t.inputTokens,
		OutputTokens:          t.outputTokens,
		TotalTokens:           t.totalTokens,
		TTFTMs:                round3(ttftMS),
		DurationMs:            round3(durationMS),
		OutputTokensPerSecond: round3(tps),
		QueueMs:               round3(t.queueMs),
		LoadMs:                round3(t.loadMs),
		PrefillMs:             prefillPtr,
		DecodeMs:              decodePtr,
		ColdStart:             t.coldStart,
		ModelSwitched:         t.modelSwitched,
		Device:                t.device,
		EndReason:             endReason,
	}
	t.mu.Unlock()

	store := s.analytics()
	if store == nil {
		return
	}
	if err := store.Record(context.Background(), rec, t.start); err != nil {
		s.logAnalyticsError(err)
	}
}
