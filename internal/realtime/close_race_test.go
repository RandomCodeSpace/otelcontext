package realtime

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestHubBroadcastDuringClientChurn broadcasts continuously while clients
// connect and disconnect, then stops the hub. This exercises the close-vs-send
// race between HandleWebSocket cleanup and Hub.Run fan-out (#327).
func TestHubBroadcastDuringClientChurn(t *testing.T) {
	hub := NewHub(nil)
	hub.flushInterval = 2 * time.Millisecond
	hub.maxBufferSize = 4
	go hub.Run()

	srv := httptest.NewServer(http.HandlerFunc(hub.HandleWebSocket))
	wsURL := "ws" + srv.URL[len("http"):]

	stopBroadcasters := make(chan struct{})
	var broadcastWg sync.WaitGroup
	for i := range 2 {
		broadcastWg.Add(1)
		go func(id int) {
			defer broadcastWg.Done()
			for n := uint(0); ; n++ {
				select {
				case <-stopBroadcasters:
					return
				default:
				}
				hub.Broadcast(LogEntry{
					ID:          n,
					Body:        "churn",
					ServiceName: "svc-a",
				})
				if n%4 == 0 {
					hub.BroadcastMetric(MetricEntry{
						Name:        "req_count",
						ServiceName: "svc-a",
						Value:       float64(id),
					})
				}
				if n%16 == 0 {
					time.Sleep(time.Millisecond)
				}
			}
		}(i)
	}

	var churnWg sync.WaitGroup
	for range 6 {
		churnWg.Add(1)
		go func() {
			defer churnWg.Done()
			for range 6 {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				conn, resp, err := websocket.Dial(ctx, wsURL, nil)
				cancel()
				if resp != nil && resp.Body != nil {
					_ = resp.Body.Close()
				}
				if err != nil {
					continue
				}
				time.Sleep(2 * time.Millisecond)
				_ = conn.CloseNow()
			}
		}()
	}

	// Keep a couple of active readers across Stop so the stop-path flush and
	// close also race against live clients.
	var liveConns []*websocket.Conn
	var liveMu sync.Mutex
	var liveReaders sync.WaitGroup
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		conn, resp, err := websocket.Dial(ctx, wsURL, nil)
		cancel()
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatalf("dial live client: %v", err)
		}
		liveMu.Lock()
		liveConns = append(liveConns, conn)
		liveMu.Unlock()
		liveReaders.Add(1)
		go func(c *websocket.Conn) {
			defer liveReaders.Done()
			readCtx, readCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer readCancel()
			for {
				if _, _, err := c.Read(readCtx); err != nil {
					return
				}
			}
		}(conn)
	}

	churnWg.Wait()

	// Stop the hub while broadcasts are still arriving.
	stopDone := make(chan struct{})
	go func() {
		hub.Stop()
		close(stopDone)
	}()

	select {
	case <-stopDone:
	case <-time.After(5 * time.Second):
		close(stopBroadcasters)
		liveMu.Lock()
		for _, c := range liveConns {
			_ = c.CloseNow()
		}
		liveMu.Unlock()
		t.Fatal("Hub.Stop timed out")
	}

	close(stopBroadcasters)
	broadcastWg.Wait()

	liveMu.Lock()
	for _, c := range liveConns {
		_ = c.CloseNow()
	}
	liveMu.Unlock()
	liveReaders.Wait()
	srv.Close()
}

// TestEventHubPublishDuringClientChurn publishes snapshots and log/metric
// batches continuously while clients connect, change their service filter, and
// disconnect, then stops the hub (#329).
func TestEventHubPublishDuringClientChurn(t *testing.T) {
	t.Run("Batches", func(t *testing.T) {
		hub := NewEventHub(nil, nil, nil)
		ctx, cancel := context.WithCancel(context.Background())
		go hub.Start(ctx, 2*time.Millisecond, 2*time.Millisecond)

		srv := httptest.NewServer(http.HandlerFunc(hub.HandleWebSocket))
		wsURL := "ws" + srv.URL[len("http"):]

		stopPub := make(chan struct{})
		var pubWg sync.WaitGroup
		pubWg.Add(1)
		go func() {
			defer pubWg.Done()
			for n := uint(0); ; n++ {
				select {
				case <-stopPub:
					return
				default:
				}
				hub.BroadcastLog(LogEntry{ID: n, Body: "log", ServiceName: "x"})
				hub.BroadcastLog(LogEntry{ID: n, Body: "log", ServiceName: "y"})
				hub.BroadcastMetric(MetricEntry{Name: "m", ServiceName: "x", Value: 1})
				hub.NotifyRefresh()
				if n%8 == 0 {
					time.Sleep(time.Millisecond)
				}
			}
		}()

		var churnWg sync.WaitGroup
		var stopSignal atomic.Bool
		for range 6 {
			churnWg.Add(1)
			go func() {
				defer churnWg.Done()
				for i := range 6 {
					dialCtx, dialCancel := context.WithTimeout(context.Background(), 2*time.Second)
					conn, resp, err := websocket.Dial(dialCtx, wsURL, nil)
					dialCancel()
					if resp != nil && resp.Body != nil {
						_ = resp.Body.Close()
					}
					if err != nil {
						if stopSignal.Load() {
							return
						}
						continue
					}
					writeCtx, writeCancel := context.WithTimeout(context.Background(), time.Second)
					if i%2 == 0 {
						_ = conn.Write(writeCtx, websocket.MessageText, []byte(`{"service":"x"}`))
					} else {
						_ = conn.Write(writeCtx, websocket.MessageText, []byte(`{"service":"y"}`))
					}
					writeCancel()
					time.Sleep(2 * time.Millisecond)
					_ = conn.CloseNow()
				}
			}()
		}

		// Let churn overlap with Stop to test HandleWebSocket vs Stop ordering.
		time.Sleep(20 * time.Millisecond)
		stopSignal.Store(true)
		cancel()

		stopDone := make(chan struct{})
		go func() {
			hub.Stop()
			close(stopDone)
		}()
		select {
		case <-stopDone:
		case <-time.After(5 * time.Second):
			close(stopPub)
			t.Fatal("EventHub.Stop timed out in Batches")
		}

		close(stopPub)
		pubWg.Wait()
		churnWg.Wait()
		srv.Close()
	})

	t.Run("Snapshots", func(t *testing.T) {
		hub := NewEventHub(nil, nil, nil)
		pub := newFakePublisher("epoch-1")
		hub.SetAggregatePublisher(pub, 2*time.Millisecond)

		ctx, cancel := context.WithCancel(context.Background())
		go hub.Start(ctx, time.Hour, time.Hour)

		srv := httptest.NewServer(http.HandlerFunc(hub.HandleWebSocket))
		wsURL := "ws" + srv.URL[len("http"):]

		stopPub := make(chan struct{})
		var pubWg sync.WaitGroup
		pubWg.Add(1)
		go func() {
			defer pubWg.Done()
			for {
				select {
				case <-stopPub:
					return
				default:
				}
				pub.rev.Add(1)
				time.Sleep(time.Millisecond)
			}
		}()

		var churnWg sync.WaitGroup
		var stopSignal atomic.Bool
		for range 6 {
			churnWg.Add(1)
			go func() {
				defer churnWg.Done()
				for i := range 6 {
					dialCtx, dialCancel := context.WithTimeout(context.Background(), 2*time.Second)
					conn, resp, err := websocket.Dial(dialCtx, wsURL, nil)
					dialCancel()
					if resp != nil && resp.Body != nil {
						_ = resp.Body.Close()
					}
					if err != nil {
						if stopSignal.Load() {
							return
						}
						continue
					}
					writeCtx, writeCancel := context.WithTimeout(context.Background(), time.Second)
					if i%2 == 0 {
						_ = conn.Write(writeCtx, websocket.MessageText, []byte(`{"service":"x"}`))
					} else {
						_ = conn.Write(writeCtx, websocket.MessageText, []byte(`{"service":""}`))
					}
					writeCancel()
					time.Sleep(2 * time.Millisecond)
					_ = conn.CloseNow()
				}
			}()
		}

		time.Sleep(20 * time.Millisecond)
		stopSignal.Store(true)
		cancel()

		stopDone := make(chan struct{})
		go func() {
			hub.Stop()
			close(stopDone)
		}()
		select {
		case <-stopDone:
		case <-time.After(5 * time.Second):
			close(stopPub)
			t.Fatal("EventHub.Stop timed out in Snapshots")
		}

		close(stopPub)
		pubWg.Wait()
		churnWg.Wait()
		srv.Close()
	})
}

// TestEventHubOverflowDisconnectsClient verifies that overflowing a client's
// bounded send queue disconnects the client, and that delivering to an already
// removed client does not log a spurious "write queue full" warning.
func TestEventHubOverflowDisconnectsClient(t *testing.T) {
	var discOnce sync.Once
	disconnected := make(chan struct{})
	hub := NewEventHub(nil, nil, func() {
		discOnce.Do(func() { close(disconnected) })
	})

	srv := httptest.NewServer(http.HandlerFunc(hub.HandleWebSocket))
	wsURL := "ws" + srv.URL[len("http"):]

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 2*time.Second)
	clientConn, resp, err := websocket.Dial(dialCtx, wsURL, nil)
	dialCancel()
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		srv.Close()
		t.Fatalf("dial: %v", err)
	}
	// Ensure cleanup runs in safe order if the test fails early.
	defer func() {
		_ = clientConn.CloseNow()
		hub.Stop()
		srv.Close()
	}()

	// Wait for registration in hub.clients.
	var cf *clientFilter
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		hub.mu.Lock()
		for _, c := range hub.clients {
			cf = c
		}
		hub.mu.Unlock()
		if cf != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if cf == nil {
		t.Fatal("client was not registered in EventHub")
	}

	// Drain on the client side only after overflow triggers removal, so the
	// server's close handshake completes immediately without hitting its 5s
	// timeout.
	readErrCh := make(chan error, 1)
	go func() {
		select {
		case <-disconnected:
		case <-time.After(3 * time.Second):
			readErrCh <- context.DeadlineExceeded
			return
		}
		readCtx, readCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer readCancel()
		for {
			if _, _, err := clientConn.Read(readCtx); err != nil {
				readErrCh <- err
				return
			}
		}
	}()

	// Push 64 KiB payloads until the socket buffer and the 256-slot client
	// queue fill up and deliver removes the slow client.
	payload := bytes.Repeat([]byte("a"), 64*1024)
	overflowed := false
	for range 2048 {
		hub.deliver(cf, payload)
		hub.mu.Lock()
		_, stillPresent := hub.clients[cf.conn]
		hub.mu.Unlock()
		if !stillPresent {
			overflowed = true
			break
		}
	}
	if !overflowed {
		t.Fatal("expected overflow to remove slow client from EventHub")
	}

	select {
	case readErr := <-readErrCh:
		if readErr == nil || readErr == context.DeadlineExceeded {
			t.Fatalf("expected client disconnect after overflow, got %v", readErr)
		}
		if status := websocket.CloseStatus(readErr); status != websocket.StatusPolicyViolation && status != -1 {
			t.Fatalf("unexpected close status %v (err=%v)", status, readErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for client to observe overflow disconnect")
	}

	slotDeadline := time.Now().Add(2 * time.Second)
	for hub.ActiveClients() > 0 && time.Now().Before(slotDeadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if got := hub.ActiveClients(); got != 0 {
		t.Fatalf("ActiveClients = %d after overflow disconnect, want 0", got)
	}

	// Delivering to a client that is already gone must not log "write queue full".
	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	hub.deliver(cf, []byte("late-message"))
	slog.SetDefault(prevLogger)
	if strings.Contains(logBuf.String(), "write queue full") {
		t.Fatalf("logged write queue full for already-removed client: %s", logBuf.String())
	}
}
