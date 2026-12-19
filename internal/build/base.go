package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// BaseImage identifies a pinned cloud base image.
type BaseImage struct {
	Name   string
	URL    string
	SHA256 string
}

// Catalog contains the supported pinned base images.
var Catalog = map[string]BaseImage{
	"ubuntu-24.04": {
		Name:   "ubuntu-24.04",
		URL:    "https://cloud-images.ubuntu.com/noble/20261215/noble-server-cloudimg-amd64.img",
		SHA256: "8b30889c4dd7210ebb9a875fb57ea0a678064afcbeea2c73fc921352dacf8757",
	},
}

// EnsureBase returns a verified cached base image, downloading it when absent.
func EnsureBase(ctx context.Context, cacheDir string, base BaseImage) (string, error) {
	if cacheDir == "" {
		return "", errors.New("cache directory is required")
	}
	if !validBaseImageName(base.Name) {
		return "", fmt.Errorf("invalid base image name %q", base.Name)
	}

	path := filepath.Join(cacheDir, base.Name+".img")
	if _, err := os.Stat(path); err == nil {
		if err := verifyFileSHA256(path, base.SHA256); err != nil {
			return "", fmt.Errorf("verify cached base image %q: %w", base.Name, err)
		}
		return path, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect cached base image: %w", err)
	}

	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", fmt.Errorf("create base image cache: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.URL, nil)
	if err != nil {
		return "", fmt.Errorf("create base image request: %w", err)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download base image %q: %w", base.Name, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download base image %q: unexpected HTTP status %s", base.Name, response.Status)
	}

	temp, err := os.CreateTemp(cacheDir, "."+base.Name+"-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temporary base image: %w", err)
	}
	tempPath := temp.Name()
	defer func() {
		_ = temp.Close()
		_ = os.Remove(tempPath)
	}()

	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(temp, hash), response.Body); err != nil {
		return "", fmt.Errorf("download base image %q: %w", base.Name, err)
	}
	actualSHA256 := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(actualSHA256, base.SHA256) {
		return "", fmt.Errorf("base image %q SHA-256 mismatch: got %s, want %s", base.Name, actualSHA256, base.SHA256)
	}
	if err := temp.Close(); err != nil {
		return "", fmt.Errorf("close temporary base image: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return "", fmt.Errorf("store base image in cache: %w", err)
	}
	return path, nil
}

// DefaultCacheDir returns the default vmforge base image cache directory.
func DefaultCacheDir() (string, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("resolve user cache directory: %w", err)
	}
	return filepath.Join(cacheDir, "vmforge"), nil
}

func validBaseImageName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		filepath.Base(name) == name && !strings.ContainsAny(name, `/\`) &&
		!strings.ContainsRune(name, 0)
}

func verifyFileSHA256(path, expected string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open image for verification: %w", err)
	}
	defer file.Close()

	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return fmt.Errorf("hash image: %w", err)
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(actual, expected) {
		return fmt.Errorf("SHA-256 mismatch: got %s, want %s", actual, expected)
	}
	return nil
}
