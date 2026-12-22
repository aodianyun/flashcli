package gpu

import "fmt"

// cudaTagFromNVMLVersion maps the NVML CUDA driver version integer to the
// host runtime tag. NVML encodes major*1000 + minor*10.
func cudaTagFromNVMLVersion(version int32) string {
	if version <= 0 {
		return ""
	}
	major := int(version / 1000)
	minor := int((version % 1000) / 10)
	return cudaTagForMajorMinor(major, minor)
}

// cudaRawFromNVMLVersion renders the NVML CUDA driver version as "major.minor".
func cudaRawFromNVMLVersion(version int32) string {
	if version <= 0 {
		return ""
	}
	major := int(version / 1000)
	minor := int((version % 1000) / 10)
	if major <= 0 {
		return ""
	}
	return fmt.Sprintf("%d.%d", major, minor)
}

func cudaTagForMajorMinor(major, minor int) string {
	switch {
	case major >= 13:
		return "130"
	case major == 12 && minor >= 8:
		return "128"
	case major == 12 && minor >= 4:
		return "124"
	case major == 12:
		return "120"
	default:
		return ""
	}
}

func nvmlMemoryUnavailable(ret int32) bool {
	return ret == 3 || ret == 13 // NVML_ERROR_NOT_SUPPORTED / FUNCTION_NOT_FOUND
}
