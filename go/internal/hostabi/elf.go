package hostabi

import (
	"debug/elf"
	"fmt"
	"strings"
)

// elfVersionNeeds reads the ELF version-needs section (.gnu.version_r)
// in-process. This is the same information readelf -V prints, but it removes
// the runtime dependency on binutils/apt (and therefore on clock/NTP health).
func elfVersionNeeds(path string) (Requirements, error) {
	f, err := elf.Open(path)
	if err != nil {
		return Requirements{}, err
	}
	defer f.Close()

	var need *elf.Section
	for _, section := range f.Sections {
		if section.Type == elf.SHT_GNU_VERNEED {
			need = section
			break
		}
	}
	if need == nil {
		// Stripped/section-less ELF: no version-needs metadata is available.
		return Requirements{}, nil
	}
	data, err := need.Data()
	if err != nil {
		return Requirements{}, fmt.Errorf("read %s: %w", need.Name, err)
	}
	dynstr := f.Section(".dynstr")
	if dynstr == nil {
		return Requirements{}, fmt.Errorf("read %s: no .dynstr section", path)
	}
	stringsData, err := dynstr.Data()
	if err != nil {
		return Requirements{}, fmt.Errorf("read .dynstr: %w", err)
	}

	order := f.ByteOrder
	names := make([]string, 0, 8)
	for off := uint64(0); off+16 <= uint64(len(data)); {
		// Elf32/Elf64 Verneed: vn_version, vn_cnt, vn_file, vn_aux, vn_next.
		count := int(order.Uint16(data[off+2:]))
		aux := uint64(order.Uint32(data[off+8:]))
		next := uint64(order.Uint32(data[off+12:]))
		for i := 0; i < count; i++ {
			pos := off + aux
			if pos+16 > uint64(len(data)) {
				return Requirements{}, fmt.Errorf("truncated Vernaux in %s", path)
			}
			// Vernaux: vna_hash, vna_flags, vna_other, vna_name, vna_next.
			nameOff := uint64(order.Uint32(data[pos+8:]))
			if name, ok := elfString(stringsData, nameOff); ok {
				names = append(names, name)
			}
			auxNext := uint64(order.Uint32(data[pos+12:]))
			if auxNext == 0 {
				break
			}
			aux += auxNext
		}
		if next == 0 {
			break
		}
		off += next
	}
	return ParseVersionText(strings.Join(names, "\n")), nil
}

func elfString(data []byte, offset uint64) (string, bool) {
	if offset >= uint64(len(data)) {
		return "", false
	}
	rest := data[offset:]
	if end := strings.IndexByte(string(rest), 0); end >= 0 {
		return string(rest[:end]), true
	}
	return string(rest), true
}
