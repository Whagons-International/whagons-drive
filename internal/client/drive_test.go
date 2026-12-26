package client

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDriveStreamsBeforeEOF(t *testing.T) {
	const size = 101 << 20
	received := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/drive/download/f-test" || r.Header.Get("X-Pageup-Signature") == "" {
			t.Error("missing signed path")
			w.WriteHeader(401)
			return
		}
		chunk := make([]byte, 1<<20)
		w.Write(chunk)
		w.(http.Flusher).Flush()
		select {
		case <-received:
		case <-time.After(5 * time.Second):
			t.Error("client buffered response")
			return
		}
		for n := len(chunk); n < size; n += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	config, err := GenerateConfig(server.URL, "test")
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(config, "test")
	if err != nil {
		t.Fatal(err)
	}
	reader, writer := io.Pipe()
	go func() { writer.CloseWithError(c.DriveDownload(t.Context(), "f-test", writer)) }()
	defer reader.Close()
	if _, err = io.ReadFull(reader, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	close(received)
	if n, err := io.Copy(io.Discard, reader); err != nil || n != size-1 {
		t.Fatalf("remaining %d: %v", n, err)
	}
}
