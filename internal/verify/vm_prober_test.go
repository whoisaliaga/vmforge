package verify

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestProbeTCPBanner(t *testing.T) {
	tests := []struct {
		name     string
		response string
		want     bool
	}{
		{name: "expected banner", response: "vmforge-ready", want: true},
		{name: "wrong banner", response: "other-service", want: false},
		{name: "connection closed", response: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			defer listener.Close()
			serverDone := make(chan error, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					serverDone <- err
					return
				}
				if tt.response != "" {
					_, err = conn.Write([]byte(tt.response))
				}
				if closeErr := conn.Close(); err == nil {
					err = closeErr
				}
				serverDone <- err
			}()

			got, err := probeTCPBanner(context.Background(), listener.Addr().String(), "vmforge-ready")
			if err != nil {
				t.Fatalf("probeTCPBanner() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("probeTCPBanner() = %t, want %t", got, tt.want)
			}
			select {
			case err := <-serverDone:
				if err != nil {
					t.Fatalf("test server error = %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("probe did not connect to the test server")
			}
		})
	}
}
