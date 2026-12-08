package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A Python engine with serve.concurrency=1 queues the second inference request
// at the gateway instead of letting the child return 429.
func TestGatewayQueuesSameModelRequest(t *testing.T) {
	entered := make(chan struct{}, 2)
	releaseChild := make(chan struct{})
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		entered <- struct{}{}
		<-releaseChild
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"child","choices":[]}`)
	}))
	defer child.Close()

	refStr := "flashcli-bundle/demo:1.0.0"
	source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	source.ready.Store(true)
	inspect := func(string) (BundleInfo, error) {
		return BundleInfo{Name: "demo", Manifest: gpuManifest(t), Capabilities: []string{"openai.chat"}, InferenceConcurrency: 1}, nil
	}
	s := gatewayTestServer(t, source, &gatewayLauncher{endpoint: child.URL}, inspect)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	do := func() int {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions",
			strings.NewReader(`{"model":"`+refStr+`","messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			t.Errorf("request: %v", err)
			return 0
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("do: %v", err)
			return 0
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	first := make(chan int, 1)
	go func() { first <- do() }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first request did not reach the child")
	}

	second := make(chan int, 1)
	go func() { second <- do() }()
	select {
	case <-entered:
		t.Fatal("second request reached the child while the only slot was busy")
	case <-time.After(150 * time.Millisecond):
	}

	close(releaseChild)
	for i, ch := range []chan int{first, second} {
		select {
		case code := <-ch:
			if code != http.StatusOK {
				t.Fatalf("request %d status = %d", i+1, code)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("request %d did not finish", i+1)
		}
	}
	select {
	case <-entered:
	default:
		t.Fatal("queued request never reached the child")
	}
	if got := s.Scheduler.ActiveRequests(refStr); got != 0 {
		t.Fatalf("lease leaked: %d", got)
	}
}

// With serve.concurrency > 1 the host queue is bypassed: both requests reach
// the bundle concurrently and the bundle's own gate decides admission.
func TestGatewayConcurrencyTwoBypassesHostQueue(t *testing.T) {
	entered := make(chan struct{}, 2)
	releaseChild := make(chan struct{})
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		entered <- struct{}{}
		<-releaseChild
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"child","choices":[]}`)
	}))
	defer child.Close()

	refStr := "flashcli-bundle/demo:1.0.0"
	source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	source.ready.Store(true)
	inspect := func(string) (BundleInfo, error) {
		return BundleInfo{Name: "demo", Manifest: gpuManifest(t), Capabilities: []string{"openai.chat"}, InferenceConcurrency: 2}, nil
	}
	s := gatewayTestServer(t, source, &gatewayLauncher{endpoint: child.URL}, inspect)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	do := func() int {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions",
			strings.NewReader(`{"model":"`+refStr+`","messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			t.Errorf("request: %v", err)
			return 0
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("do: %v", err)
			return 0
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	first := make(chan int, 1)
	second := make(chan int, 1)
	go func() { first <- do() }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first request did not reach the child")
	}
	go func() { second <- do() }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("second request was host-queued despite concurrency=2")
	}
	close(releaseChild)
	for i, ch := range []chan int{first, second} {
		select {
		case code := <-ch:
			if code != http.StatusOK {
				t.Fatalf("request %d status = %d", i+1, code)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("request %d did not finish", i+1)
		}
	}
}
