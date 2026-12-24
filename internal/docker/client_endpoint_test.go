package docker

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

// IQD-WIN-003/004: NewEndpoint работает через платформенный транспорт (unix-socket/named pipe).
func TestNewEndpointTransport(t *testing.T) {
	var ep string
	if platform.IsWindows() {
		ep = fmt.Sprintf(`\\.\pipe\iqd-test-docker-%d`, time.Now().UnixNano())
	} else {
		// Короткий путь: sun_path ограничен ~104 байтами.
		dir, err := os.MkdirTemp("/tmp", "iqd-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		ep = filepath.Join(dir, "docker.sock")
	}
	ln, err := platform.ListenEndpoint(ep)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	c := NewEndpoint(ep)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("Ping через %s: %v", platform.ExecutorTransport(), err)
	}
}
