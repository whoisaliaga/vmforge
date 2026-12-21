package pipeline

import (
	"reflect"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/manifest"
)

func TestParsePackageVersions(t *testing.T) {
	got, err := parsePackageVersions("nginx 1.24.0-2ubuntu7\ndocker.io 24.0.5-0ubuntu1\n")
	want := []manifest.PackageVersion{
		{Package: "nginx", Version: "1.24.0-2ubuntu7"},
		{Package: "docker.io", Version: "24.0.5-0ubuntu1"},
	}
	if err != nil {
		t.Fatalf("parsePackageVersions() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parsePackageVersions() = %#v, want %#v", got, want)
	}
	if empty, err := parsePackageVersions(""); err != nil || len(empty) != 0 {
		t.Fatalf("parsePackageVersions(empty) = %#v, %v", empty, err)
	}
	if _, err := parsePackageVersions("malformed\n"); err == nil {
		t.Fatal("parsePackageVersions(malformed) error = nil")
	}
}
