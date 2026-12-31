package server

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/version"
)

const (
	wsSystemTTL  = 2 * time.Second
	wsModelsTTL  = 2 * time.Second
	wsStorageTTL = 60 * time.Second
)

// wsSnapshotCache shares expensive cache walks and GPU probes across all
// WebSocket clients. Without it every desktop client re-walked the model and
// storage trees every two seconds.
type wsSnapshotCache struct {
	systemMu sync.Mutex
	systemAt time.Time
	system   map[string]any

	modelsMu sync.Mutex
	modelsAt time.Time
	models   map[string]any

	storageMu sync.Mutex
	storageAt time.Time
	storage   []host.Area
}

type wsClient struct {
	conn *websocket.Conn
	out  chan []byte

	modelsAt  time.Time
	storageAt time.Time
}

func (c *wsClient) send(v any) {
	blob, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.sendBytes(blob)
}

func (c *wsClient) sendBytes(blob []byte) {
	select {
	case c.out <- blob:
	default: // slow client: drop rather than block the daemon
	}
}

func (c *wsClient) writeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case blob := <-c.out:
			wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := c.conn.Write(wctx, websocket.MessageText, blob)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// ws streams realtime snapshots (system/models/storage/mirror) and job progress.
func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	client := &wsClient{conn: conn, out: make(chan []byte, 64)}
	s.addWSClient(client)
	defer s.removeWSClient(client)
	logCh, unsubscribe := SubscribeLogs()
	defer unsubscribe()

	ctx := r.Context()
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()
	go client.writeLoop(ctx)

	client.send(map[string]any{
		"type":             "hello",
		"version":          version.Version,
		"protocol_version": version.ProtocolVersion,
	})
	client.send(map[string]any{"type": "system", "data": s.cachedSystemSnapshot(ctx)})
	s.sendWSSnapshots(ctx, client)

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	snapTicker := time.NewTicker(2 * time.Second)
	defer snapTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			client.send(map[string]any{"type": "system", "data": s.cachedSystemSnapshot(ctx)})
		case <-snapTicker.C:
			s.sendWSSnapshots(ctx, client)
		case line, ok := <-logCh:
			if !ok {
				return
			}
			client.send(map[string]any{"type": "logs", "data": map[string]any{"lines": []string{line}}})
		}
	}
}

func (s *Server) sendWSSnapshots(ctx context.Context, client *wsClient) {
	if s.Source != nil {
		if data, at := s.cachedModelsSnapshot(ctx); data != nil && at.After(client.modelsAt) {
			client.send(map[string]any{"type": "models", "data": data})
			client.modelsAt = at
		}
		if areas, at := s.cachedStorageSnapshot(ctx); areas != nil && at.After(client.storageAt) {
			client.send(map[string]any{
				"type": "storage",
				"data": map[string]any{"areas": areas},
			})
			client.storageAt = at
		}
	}
	client.send(map[string]any{"type": "mirror", "data": mirrorState()})
}

func (s *Server) cachedSystemSnapshot(ctx context.Context) map[string]any {
	c := &s.wsSnap
	c.systemMu.Lock()
	defer c.systemMu.Unlock()
	if c.system != nil && time.Since(c.systemAt) < wsSystemTTL {
		return c.system
	}
	data := s.systemSnapshot(ctx)
	c.system = data
	c.systemAt = time.Now()
	return data
}

func (s *Server) cachedModelsSnapshot(ctx context.Context) (map[string]any, time.Time) {
	c := &s.wsSnap
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	if c.models != nil && time.Since(c.modelsAt) < wsModelsTTL {
		return c.models, c.modelsAt
	}
	models, err := s.Source.Models(ctx)
	if err != nil {
		return nil, time.Time{}
	}
	data := map[string]any{"models": s.modelViews(ctx, models), "loaded": s.loadedWithStats(ctx)}
	c.models = data
	c.modelsAt = time.Now()
	return data, c.modelsAt
}

func (s *Server) cachedStorageSnapshot(ctx context.Context) ([]host.Area, time.Time) {
	c := &s.wsSnap
	c.storageMu.Lock()
	defer c.storageMu.Unlock()
	if c.storage != nil && time.Since(c.storageAt) < wsStorageTTL {
		return c.storage, c.storageAt
	}
	areas, err := s.Source.Storage(ctx)
	if err != nil {
		return nil, time.Time{}
	}
	c.storage = areas
	c.storageAt = time.Now()
	return areas, c.storageAt
}

// invalidateWSSnapshots forces the next WebSocket tick to recompute model and
// storage state after a preload, resident change, job, or cleanup.
func (s *Server) invalidateWSSnapshots() {
	c := &s.wsSnap
	c.modelsMu.Lock()
	c.modelsAt = time.Time{}
	c.modelsMu.Unlock()
	c.storageMu.Lock()
	c.storageAt = time.Time{}
	c.storageMu.Unlock()
}

func (s *Server) addWSClient(c *wsClient) {
	s.wsMu.Lock()
	if s.wsClients == nil {
		s.wsClients = map[*wsClient]struct{}{}
	}
	s.wsClients[c] = struct{}{}
	s.wsMu.Unlock()
}

func (s *Server) removeWSClient(c *wsClient) {
	s.wsMu.Lock()
	delete(s.wsClients, c)
	s.wsMu.Unlock()
}

func (s *Server) broadcastWS(v any) {
	blob, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.wsMu.Lock()
	for c := range s.wsClients {
		c.sendBytes(blob)
	}
	s.wsMu.Unlock()
}

// forwardJobs pushes job progress to every WebSocket client.
func (s *Server) forwardJobs(ctx context.Context) {
	if s.Jobs == nil {
		return
	}
	ch, cancel := s.Jobs.Subscribe()
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case u, ok := <-ch:
			if !ok {
				return
			}
			// Only lifecycle transitions change the model list; per-percent
			// progress events must not force a filesystem walk.
			if u.State != "running" || u.Event.Phase == "start" || u.Event.Phase == "done" || u.Event.Phase == "failed" {
				s.invalidateWSSnapshots()
			}
			s.broadcastWS(map[string]any{"type": "job", "data": u})
		}
	}
}
