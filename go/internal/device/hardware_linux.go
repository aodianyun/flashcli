//go:build linux

package device

import "context"

// hostHardware reads the same DMI values as `dmidecode -s system-*` without
// requiring root. The server owns normalization.
func hostHardware(context.Context) Hardware {
	return Hardware{
		Vendor: readTrimmed("/sys/class/dmi/id/sys_vendor"),
		Model:  readTrimmed("/sys/class/dmi/id/product_name"),
		Serial: readTrimmed("/sys/class/dmi/id/product_serial"),
	}
}
