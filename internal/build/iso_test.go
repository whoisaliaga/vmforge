package build_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/build"
	"github.com/whoisaliaga/vmforge/internal/render"
)

const testSectorSize = 2048

type isoFileRecord struct {
	Extent uint32
	Length uint32
}

func TestWriteSeedISO(t *testing.T) {
	userData := bytes.Repeat([]byte("user-data spanning sectors\n"), 240)
	metaData := bytes.Repeat([]byte("meta-data spanning sectors\n"), 220)
	networkConfig := bytes.Repeat([]byte("network config spanning sectors\n"), 90)

	tests := []struct {
		name          string
		networkConfig []byte
	}{
		{name: "without network config"},
		{name: "with network config", networkConfig: networkConfig},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := t.TempDir() + "/seed.iso"
			seed := render.Seed{
				UserData:      userData,
				MetaData:      metaData,
				NetworkConfig: tt.networkConfig,
			}
			if err := build.WriteSeedISO(path, seed); err != nil {
				t.Fatalf("WriteSeedISO() error = %v", err)
			}

			files, records := parseSeedISO(t, path)
			expected := []struct {
				name string
				data []byte
			}{
				{name: "USER-DATA;1", data: seed.UserData},
				{name: "META-DATA;1", data: seed.MetaData},
			}
			if len(seed.NetworkConfig) != 0 {
				expected = append(expected, struct {
					name string
					data []byte
				}{name: "NETWORK-CONFIG;1", data: seed.NetworkConfig})
			}
			if len(files) != len(expected) {
				t.Fatalf("file count = %d, want %d", len(files), len(expected))
			}

			nextExtent := uint32(21)
			for _, want := range expected {
				record, ok := records[want.name]
				if !ok {
					t.Errorf("root directory has no %s record", want.name)
					continue
				}
				if record.Extent != nextExtent {
					t.Errorf("%s extent = %d, want %d", want.name, record.Extent, nextExtent)
				}
				if record.Length != uint32(len(want.data)) {
					t.Errorf("%s length = %d, want %d", want.name, record.Length, len(want.data))
				}
				if !bytes.Equal(files[want.name], want.data) {
					t.Errorf("%s reconstructed content differs from input", want.name)
				}
				nextExtent += uint32((len(want.data) + testSectorSize - 1) / testSectorSize)
			}
		})
	}
}

func parseSeedISO(t *testing.T, path string) (map[string][]byte, map[string]isoFileRecord) {
	t.Helper()
	image, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read seed ISO: %v", err)
	}
	if len(image) < 21*testSectorSize || len(image)%testSectorSize != 0 {
		t.Fatalf("ISO length = %d, want at least 21 complete sectors", len(image))
	}

	pvd := image[16*testSectorSize : 17*testSectorSize]
	if pvd[0] != 1 || string(pvd[1:6]) != "CD001" || pvd[6] != 1 {
		t.Fatalf("invalid primary volume descriptor header: %v", pvd[:7])
	}
	wantVolumeID := "CIDATA" + strings.Repeat(" ", 26)
	if got := string(pvd[40:72]); got != wantVolumeID {
		t.Errorf("volume identifier = %q, want %q", got, wantVolumeID)
	}
	assertBothEndian32(t, "volume space size", pvd[80:88], uint32(len(image)/testSectorSize))
	assertBothEndian16(t, "volume set size", pvd[120:124], 1)
	assertBothEndian16(t, "volume sequence number", pvd[124:128], 1)
	assertBothEndian16(t, "logical block size", pvd[128:132], testSectorSize)
	assertBothEndian32(t, "path table size", pvd[132:140], 10)
	if got := binary.LittleEndian.Uint32(pvd[140:144]); got != 18 {
		t.Errorf("little-endian path table extent = %d, want 18", got)
	}
	if got := binary.BigEndian.Uint32(pvd[148:152]); got != 19 {
		t.Errorf("big-endian path table extent = %d, want 19", got)
	}

	terminator := image[17*testSectorSize : 18*testSectorSize]
	if terminator[0] != 255 || string(terminator[1:6]) != "CD001" || terminator[6] != 1 {
		t.Errorf("invalid volume descriptor terminator: %v", terminator[:7])
	}
	assertPathTable(t, image[18*testSectorSize:18*testSectorSize+10], binary.LittleEndian)
	assertPathTable(t, image[19*testSectorSize:19*testSectorSize+10], binary.BigEndian)

	rootName, rootExtent, rootLength, rootFlags := parseISODirectoryRecord(t, pvd[156:190])
	if rootName != "\x00" || rootExtent != 20 || rootLength != testSectorSize || rootFlags != 2 {
		t.Errorf("PVD root record = (%q, %d, %d, %d), want (root, 20, 2048, directory)", rootName, rootExtent, rootLength, rootFlags)
	}

	root := image[20*testSectorSize : 21*testSectorSize]
	files := make(map[string][]byte)
	records := make(map[string]isoFileRecord)
	dotEntries := 0
	for offset := 0; offset < len(root); {
		recordLength := int(root[offset])
		if recordLength == 0 {
			break
		}
		if recordLength < 34 || offset+recordLength > len(root) {
			t.Fatalf("invalid root directory record length %d at offset %d", recordLength, offset)
		}
		name, extent, length, flags := parseISODirectoryRecord(t, root[offset:offset+recordLength])
		switch name {
		case "\x00", "\x01":
			dotEntries++
			if extent != 20 || length != testSectorSize || flags != 2 {
				t.Errorf("invalid dot directory record %q: extent=%d length=%d flags=%d", name, extent, length, flags)
			}
		default:
			if flags != 0 {
				t.Errorf("%s flags = %d, want regular file", name, flags)
			}
			if _, exists := records[name]; exists {
				t.Fatalf("duplicate root directory record %q", name)
			}
			start := uint64(extent) * testSectorSize
			end := start + uint64(length)
			if end > uint64(len(image)) {
				t.Fatalf("%s data range [%d,%d) exceeds ISO length %d", name, start, end, len(image))
			}
			records[name] = isoFileRecord{Extent: extent, Length: length}
			files[name] = image[start:end]
		}
		offset += recordLength
	}
	if dotEntries != 2 {
		t.Errorf("dot directory entry count = %d, want 2", dotEntries)
	}
	return files, records
}

func parseISODirectoryRecord(t *testing.T, record []byte) (name string, extent, length uint32, flags byte) {
	t.Helper()
	if len(record) < 34 || int(record[0]) > len(record) {
		t.Fatalf("invalid ISO directory record length: %d", len(record))
	}
	nameLength := int(record[32])
	if len(record) < 33+nameLength {
		t.Fatalf("short ISO directory record: %d bytes for name length %d", len(record), nameLength)
	}
	littleExtent := binary.LittleEndian.Uint32(record[2:6])
	bigExtent := binary.BigEndian.Uint32(record[6:10])
	if littleExtent != bigExtent {
		t.Errorf("directory extent differs between byte orders: %d != %d", littleExtent, bigExtent)
	}
	littleLength := binary.LittleEndian.Uint32(record[10:14])
	bigLength := binary.BigEndian.Uint32(record[14:18])
	if littleLength != bigLength {
		t.Errorf("directory length differs between byte orders: %d != %d", littleLength, bigLength)
	}
	assertBothEndian16(t, "directory volume sequence number", record[28:32], 1)
	return string(record[33 : 33+nameLength]), littleExtent, littleLength, record[25]
}

func assertPathTable(t *testing.T, table []byte, order binary.ByteOrder) {
	t.Helper()
	if len(table) != 10 || table[0] != 1 || table[1] != 0 || table[8] != 0 || table[9] != 0 {
		t.Fatalf("invalid root path table record: %v", table)
	}
	if got := order.Uint32(table[2:6]); got != 20 {
		t.Errorf("path table root extent = %d, want 20", got)
	}
	if got := order.Uint16(table[6:8]); got != 1 {
		t.Errorf("path table parent index = %d, want 1", got)
	}
}

func assertBothEndian16(t *testing.T, field string, data []byte, want uint16) {
	t.Helper()
	if len(data) != 4 {
		t.Fatalf("%s field length = %d, want 4", field, len(data))
	}
	little := binary.LittleEndian.Uint16(data[:2])
	big := binary.BigEndian.Uint16(data[2:])
	if little != want || big != want {
		t.Errorf("%s = (%d, %d), want %d in both byte orders", field, little, big, want)
	}
}

func assertBothEndian32(t *testing.T, field string, data []byte, want uint32) {
	t.Helper()
	if len(data) != 8 {
		t.Fatalf("%s field length = %d, want 8", field, len(data))
	}
	little := binary.LittleEndian.Uint32(data[:4])
	big := binary.BigEndian.Uint32(data[4:])
	if little != want || big != want {
		t.Errorf("%s = (%d, %d), want %d in both byte orders", field, little, big, want)
	}
}

func (r isoFileRecord) String() string {
	return fmt.Sprintf("extent=%d length=%d", r.Extent, r.Length)
}
