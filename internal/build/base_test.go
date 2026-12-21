package build_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/build"
)

func TestEnsureBase(t *testing.T) {
	tests := []struct {
		name         string
		baseName     string
		served       string
		cached       *string
		hashContent  string
		wantError    string
		wantHits     int32
		wantContents string
	}{
		{
			name:         "download and verify",
			baseName:     "test-base",
			served:       "verified base image",
			hashContent:  "verified base image",
			wantHits:     1,
			wantContents: "verified base image",
		},
		{
			name:        "download checksum mismatch",
			baseName:    "test-base",
			served:      "unexpected image",
			hashContent: "expected image",
			wantError:   "SHA-256 mismatch",
			wantHits:    1,
		},
		{
			name:         "cached reuse without another request",
			baseName:     "test-base",
			served:       "server must not be used",
			cached:       stringPointer("cached verified image"),
			hashContent:  "cached verified image",
			wantHits:     0,
			wantContents: "cached verified image",
		},
		{
			name:        "cached checksum is reverified",
			baseName:    "test-base",
			served:      "server must not be used",
			cached:      stringPointer("corrupted cache"),
			hashContent: "expected cached image",
			wantError:   "SHA-256 mismatch",
			wantHits:    0,
		},
		{
			name:        "unsafe base name",
			baseName:    "../outside",
			served:      "server must not be used",
			hashContent: "server must not be used",
			wantError:   "invalid base image name",
			wantHits:    0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				_, _ = w.Write([]byte(tt.served))
			}))
			defer server.Close()

			cacheDir := filepath.Join(t.TempDir(), "cache")
			sum := sha256.Sum256([]byte(tt.hashContent))
			base := build.BaseImage{
				Name:   tt.baseName,
				URL:    server.URL,
				SHA256: hex.EncodeToString(sum[:]),
			}
			if tt.cached != nil {
				if err := os.MkdirAll(cacheDir, 0o755); err != nil {
					t.Fatalf("create cache directory: %v", err)
				}
				path := filepath.Join(cacheDir, "test-base.img")
				if err := os.WriteFile(path, []byte(*tt.cached), 0o644); err != nil {
					t.Fatalf("populate cache: %v", err)
				}
			}

			path, err := build.EnsureBase(context.Background(), cacheDir, base)
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("EnsureBase() error = %v, want error containing %q", err, tt.wantError)
				}
				if tt.baseName == "test-base" {
					if _, statErr := os.Stat(filepath.Join(cacheDir, "test-base.img")); tt.cached == nil && !os.IsNotExist(statErr) {
						t.Errorf("checksum mismatch left a final cached image: %v", statErr)
					}
				}
			} else {
				if err != nil {
					t.Fatalf("EnsureBase() error = %v", err)
				}
				wantPath := filepath.Join(cacheDir, "test-base.img")
				if path != wantPath {
					t.Errorf("EnsureBase() path = %q, want %q", path, wantPath)
				}
				contents, readErr := os.ReadFile(path)
				if readErr != nil {
					t.Fatalf("read cached image: %v", readErr)
				}
				if string(contents) != tt.wantContents {
					t.Errorf("cached contents = %q, want %q", contents, tt.wantContents)
				}

				before := hits.Load()
				secondPath, secondErr := build.EnsureBase(context.Background(), cacheDir, base)
				if secondErr != nil || secondPath != path {
					t.Fatalf("second EnsureBase() = (%q, %v), want (%q, nil)", secondPath, secondErr, path)
				}
				if after := hits.Load(); after != before {
					t.Errorf("cached reuse changed server hits from %d to %d", before, after)
				}
			}
			if got := hits.Load(); got != tt.wantHits {
				t.Errorf("server hits = %d, want %d", got, tt.wantHits)
			}
		})
	}
}

func TestDefaultCacheDir(t *testing.T) {
	cacheRoot := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	got, err := build.DefaultCacheDir()
	if err != nil {
		t.Fatalf("DefaultCacheDir() error = %v", err)
	}
	want := filepath.Join(cacheRoot, "vmforge")
	if got != want {
		t.Errorf("DefaultCacheDir() = %q, want %q", got, want)
	}
}

func stringPointer(value string) *string {
	return &value
}
