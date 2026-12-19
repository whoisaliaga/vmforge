package pipeline

import (
	"reflect"
	"testing"
)

func TestTopologyConvertArgsDefaultIsUncompressed(t *testing.T) {
	got := topologyConvertArgs("/work/o.qcow2", "/out/n.qcow2", false)
	want := []string{"convert", "-O", "qcow2", "/work/o.qcow2", "/out/n.qcow2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("topologyConvertArgs(compress=false) = %v, want %v (same format as v1 flatten)", got, want)
	}
}

func TestTopologyConvertArgsCompressedUsesZstd(t *testing.T) {
	got := topologyConvertArgs("/work/o.qcow2", "/out/n.qcow2", true)
	want := []string{"convert", "-c", "-O", "qcow2", "-o", "compression_type=zstd", "/work/o.qcow2", "/out/n.qcow2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("topologyConvertArgs(compress=true) = %v, want %v", got, want)
	}
}
