package build

import (
	"encoding/binary"
	"fmt"
	"os"

	"github.com/whoisaliaga/vmforge/internal/render"
)

const (
	isoSectorSize       = 2048
	isoPVDSector        = 16
	isoTerminatorSector = 17
	isoLPathTableSector = 18
	isoMPathTableSector = 19
	isoRootSector       = 20
	isoFirstFileSector  = 21
	isoPathTableSize    = 10
)

type seedFile struct {
	name   string
	data   []byte
	extent uint32
}

// WriteSeedISO writes a minimal ISO9660 NoCloud seed image.
func WriteSeedISO(path string, seed render.Seed) error {
	files := []seedFile{
		{name: "USER-DATA;1", data: seed.UserData},
		{name: "META-DATA;1", data: seed.MetaData},
	}
	if len(seed.NetworkConfig) != 0 {
		files = append(files, seedFile{name: "NETWORK-CONFIG;1", data: seed.NetworkConfig})
	}

	nextSector := uint64(isoFirstFileSector)
	for i := range files {
		if uint64(len(files[i].data)) > uint64(1<<32-1) {
			return fmt.Errorf("seed file %s exceeds the ISO9660 size limit", files[i].name)
		}
		files[i].extent = uint32(nextSector)
		nextSector += (uint64(len(files[i].data)) + isoSectorSize - 1) / isoSectorSize
	}
	maxInt := uint64(^uint(0) >> 1)
	if nextSector > uint64(1<<32-1) || nextSector > maxInt/isoSectorSize {
		return fmt.Errorf("seed image exceeds the ISO9660 size limit")
	}

	image := make([]byte, int(nextSector)*isoSectorSize)
	writePrimaryVolumeDescriptor(image[isoPVDSector*isoSectorSize:(isoPVDSector+1)*isoSectorSize], uint32(nextSector))
	terminator := image[isoTerminatorSector*isoSectorSize : (isoTerminatorSector+1)*isoSectorSize]
	terminator[0] = 255
	copy(terminator[1:6], "CD001")
	terminator[6] = 1
	writePathTable(image[isoLPathTableSector*isoSectorSize:(isoLPathTableSector+1)*isoSectorSize], binary.LittleEndian)
	writePathTable(image[isoMPathTableSector*isoSectorSize:(isoMPathTableSector+1)*isoSectorSize], binary.BigEndian)

	root := image[isoRootSector*isoSectorSize : (isoRootSector+1)*isoSectorSize]
	offset := writeDirectoryRecord(root, isoRootSector, isoSectorSize, 2, []byte{0})
	offset += writeDirectoryRecord(root[offset:], isoRootSector, isoSectorSize, 2, []byte{1})
	for _, file := range files {
		offset += writeDirectoryRecord(root[offset:], file.extent, uint32(len(file.data)), 0, []byte(file.name))
		copy(image[int(file.extent)*isoSectorSize:], file.data)
	}

	if err := os.WriteFile(path, image, 0o644); err != nil {
		return fmt.Errorf("write seed ISO: %w", err)
	}
	return nil
}

func writePrimaryVolumeDescriptor(pvd []byte, volumeSectors uint32) {
	pvd[0] = 1
	copy(pvd[1:6], "CD001")
	pvd[6] = 1
	writePaddedField(pvd[8:40], "", ' ')
	writePaddedField(pvd[40:72], "CIDATA", ' ')
	putBothEndian32(pvd[80:88], volumeSectors)
	putBothEndian16(pvd[120:124], 1)
	putBothEndian16(pvd[124:128], 1)
	putBothEndian16(pvd[128:132], isoSectorSize)
	putBothEndian32(pvd[132:140], isoPathTableSize)
	binary.LittleEndian.PutUint32(pvd[140:144], isoLPathTableSector)
	binary.BigEndian.PutUint32(pvd[148:152], isoMPathTableSector)
	writeDirectoryRecord(pvd[156:190], isoRootSector, isoSectorSize, 2, []byte{0})

	writePaddedField(pvd[190:318], "", ' ')
	writePaddedField(pvd[318:446], "", ' ')
	writePaddedField(pvd[446:574], "", ' ')
	writePaddedField(pvd[574:702], "", ' ')
	writePaddedField(pvd[702:739], "", ' ')
	writePaddedField(pvd[739:776], "", ' ')
	writePaddedField(pvd[776:813], "", ' ')
	for _, timestamp := range [][]byte{pvd[813:830], pvd[830:847], pvd[847:864], pvd[864:881]} {
		writePaddedField(timestamp[:16], "", '0')
	}
	pvd[881] = 1
}

func writePathTable(table []byte, order binary.ByteOrder) {
	table[0] = 1
	order.PutUint32(table[2:6], isoRootSector)
	order.PutUint16(table[6:8], 1)
	table[8] = 0
}

func writeDirectoryRecord(record []byte, extent, length uint32, flags byte, identifier []byte) int {
	recordLength := 33 + len(identifier)
	if recordLength%2 != 0 {
		recordLength++
	}
	record[0] = byte(recordLength)
	putBothEndian32(record[2:10], extent)
	putBothEndian32(record[10:18], length)
	record[25] = flags
	putBothEndian16(record[28:32], 1)
	record[32] = byte(len(identifier))
	copy(record[33:], identifier)
	return recordLength
}

func putBothEndian16(field []byte, value uint16) {
	binary.LittleEndian.PutUint16(field[:2], value)
	binary.BigEndian.PutUint16(field[2:4], value)
}

func putBothEndian32(field []byte, value uint32) {
	binary.LittleEndian.PutUint32(field[:4], value)
	binary.BigEndian.PutUint32(field[4:8], value)
}

func writePaddedField(field []byte, value string, padding byte) {
	for i := range field {
		field[i] = padding
	}
	copy(field, value)
}
