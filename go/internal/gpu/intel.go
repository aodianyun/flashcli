package gpu

import "strings"

// Intel architecture tokens used in bundle environment keys. Keep this table
// as the single source of truth for converting PCI device IDs into canonical
// accelerator tokens.
const (
	IntelArchXeLP   = "xelp"
	IntelArchXeLPG  = "xelpg"
	IntelArchXeHPG  = "xehpg"
	IntelArchXeHPC  = "xehpc"
	IntelArchXe2LPG = "xe2lpg"
	IntelArchXe2HPG = "xe2hpg"
	IntelArchXe3    = "xe3"
	IntelArchXe     = "xe"
)

var intelIntegratedDevices = map[uint32]string{
	// Xe-LP (Gen12): Tiger Lake, Rocket Lake, Alder Lake, Raptor Lake iGPUs.
	0x4C80: IntelArchXeLP, 0x4C8A: IntelArchXeLP, 0x4C8B: IntelArchXeLP, 0x4C8C: IntelArchXeLP, 0x4C90: IntelArchXeLP, 0x4C9A: IntelArchXeLP,
	0x9A40: IntelArchXeLP, 0x9A49: IntelArchXeLP, 0x9A59: IntelArchXeLP, 0x9A60: IntelArchXeLP, 0x9A68: IntelArchXeLP, 0x9A70: IntelArchXeLP, 0x9A78: IntelArchXeLP,
	0x46A0: IntelArchXeLP, 0x46A1: IntelArchXeLP, 0x46A2: IntelArchXeLP, 0x46A3: IntelArchXeLP, 0x46A6: IntelArchXeLP, 0x46B0: IntelArchXeLP, 0x46B1: IntelArchXeLP, 0x46B2: IntelArchXeLP, 0x46B3: IntelArchXeLP,
	0x4690: IntelArchXeLP, 0x4691: IntelArchXeLP, 0x4692: IntelArchXeLP, 0x4693: IntelArchXeLP,
	0x4680: IntelArchXeLP, 0x4681: IntelArchXeLP, 0x4682: IntelArchXeLP, 0x4683: IntelArchXeLP, 0x4688: IntelArchXeLP, 0x4689: IntelArchXeLP, 0x468A: IntelArchXeLP, 0x468B: IntelArchXeLP,
	0xA780: IntelArchXeLP, 0xA781: IntelArchXeLP, 0xA782: IntelArchXeLP, 0xA783: IntelArchXeLP, 0xA788: IntelArchXeLP, 0xA789: IntelArchXeLP, 0xA78A: IntelArchXeLP, 0xA78B: IntelArchXeLP,
	0xA7A0: IntelArchXeLP, 0xA7A1: IntelArchXeLP, 0xA7A2: IntelArchXeLP, 0xA7A3: IntelArchXeLP, 0xA7A6: IntelArchXeLP, 0xA7A8: IntelArchXeLP, 0xA7AC: IntelArchXeLP, 0xA7AD: IntelArchXeLP,
	// Xe-LPG: Meteor Lake iGPUs.
	0x7D40: IntelArchXeLPG, 0x7D41: IntelArchXeLPG, 0x7D45: IntelArchXeLPG, 0x7D55: IntelArchXeLPG, 0x7D60: IntelArchXeLPG, 0x7DD5: IntelArchXeLPG,
	// Xe2-LPG: Lunar Lake iGPUs.
	0x6420: IntelArchXe2LPG, 0x6421: IntelArchXe2LPG, 0x6422: IntelArchXe2LPG, 0x6423: IntelArchXe2LPG,
	// Xe3 iGPUs.
	0xB080: IntelArchXe3, 0xB081: IntelArchXe3, 0xB082: IntelArchXe3, 0xB083: IntelArchXe3, 0xB0A0: IntelArchXe3, 0xB0A1: IntelArchXe3, 0xB0A2: IntelArchXe3, 0xB0A3: IntelArchXe3,
}

var intelDiscreteDevices = map[uint32]string{
	// Xe-HPG: Arc A-series (Alchemist) discrete GPUs.
	0x56A0: IntelArchXeHPG, 0x56A1: IntelArchXeHPG, 0x56A2: IntelArchXeHPG, 0x56A5: IntelArchXeHPG, 0x56A6: IntelArchXeHPG, 0x5690: IntelArchXeHPG, 0x5691: IntelArchXeHPG, 0x5692: IntelArchXeHPG, 0x5693: IntelArchXeHPG, 0x5694: IntelArchXeHPG, 0x5695: IntelArchXeHPG,
	// Xe2-HPG: Arc B-series (Battlemage) discrete GPUs.
	0xE20B: IntelArchXe2HPG, 0xE20C: IntelArchXe2HPG, 0xE20D: IntelArchXe2HPG, 0xE210: IntelArchXe2HPG, 0xE211: IntelArchXe2HPG, 0xE212: IntelArchXe2HPG, 0xE215: IntelArchXe2HPG, 0xE216: IntelArchXe2HPG, 0xE220: IntelArchXe2HPG,
	// Xe-HPC (data center) device IDs are intentionally absent until verified;
	// unknown discrete devices still report the generic xe token.
}

// IntelArchForDevice maps an Intel PCI device ID to its canonical architecture
// token and integrated/discrete classification. Unknown Intel devices report
// the generic xe token instead of guessing a specific architecture.
func IntelArchForDevice(deviceID uint32) (arch string, integrated bool) {
	if arch, ok := intelIntegratedDevices[deviceID]; ok {
		return arch, true
	}
	if arch, ok := intelDiscreteDevices[deviceID]; ok {
		return arch, false
	}
	return IntelArchXe, false
}

// IsIntelArchToken reports whether a platform-tail token is an Intel GPU
// architecture token.
func IsIntelArchToken(token string) bool {
	token = strings.ToLower(strings.TrimSpace(token))
	switch token {
	case IntelArchXeLP, IntelArchXeLPG, IntelArchXeHPG, IntelArchXeHPC, IntelArchXe2LPG, IntelArchXe2HPG, IntelArchXe3, IntelArchXe:
		return true
	}
	return false
}

// effectiveIntelMemory computes GPU-usable memory from adapter memory limits
// and WDDM usage counters. Integrated parts use the shared-memory budget and
// cap available memory by current host availability; discrete parts use
// dedicated VRAM.
func effectiveIntelMemory(integrated bool, sharedTotal, dedicatedTotal, sharedUsed, dedicatedUsed, hostAvailable uint64) (total, used, free int64) {
	if integrated {
		if sharedTotal == 0 {
			total = int64(dedicatedTotal)
		} else {
			total = int64(sharedTotal)
		}
		if total <= 0 {
			return 0, 0, 0
		}
		u := int64(sharedUsed + dedicatedUsed)
		if u < 0 {
			u = 0
		}
		if u > total {
			u = total
		}
		f := total - u
		if hostAvailable > 0 && int64(hostAvailable) < f {
			f = int64(hostAvailable)
		}
		return total, u, f
	}
	total = int64(dedicatedTotal)
	if total <= 0 {
		total = int64(sharedTotal)
	}
	u := int64(dedicatedUsed)
	if u > total {
		u = total
	}
	f := total - u
	return total, u, f
}
