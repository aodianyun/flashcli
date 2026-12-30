package gpu

// HostCheck is one accelerator-environment diagnostic surfaced by doctor.
// Platform adapters emit checks only for hardware/runtime combinations they
// actually manage.
type HostCheck struct {
	Name     string
	OK       bool
	Optional bool
	Detail   string
}
