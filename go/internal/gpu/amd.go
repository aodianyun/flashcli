package gpu

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Accelerator is one detected accelerator family. It is the vendor-neutral
// result consumed by preflight, the CLI, and flashserver.
type Accelerator struct {
	Vendor     string
	Kind       string
	Model      string
	Accel      string
	RuntimeTag string
	Driver     string
	Unified    bool
	Devices    []Device
	UUIDs      []string
}

// DetectAMD probes the native Linux AMD driver stack. It returns nil when no
// AMD GPU is visible (including WSL, which exposes /dev/dxg instead of
// /dev/kfd and is not supported yet).
func DetectAMD(ctx context.Context) *Accelerator {
	if runtime.GOOS != "linux" {
		return nil
	}
	if _, err := os.Stat("/dev/kfd"); err != nil {
		return nil
	}
	acc := &Accelerator{Vendor: "amd", Kind: "rocm"}
	acc.RuntimeTag = rocmTagFromEnv()
	if acc.RuntimeTag == "" {
		acc.RuntimeTag = detectROCmTag(ctx)
	}
	gfx, model, devices := probeAMDDevices(ctx, acc.RuntimeTag)
	acc.Accel, acc.Model, acc.Devices = gfx, model, devices
	if acc.Accel == "" {
		acc.Accel = detectAMDGFXFromTools(ctx)
	}
	if acc.Accel == "" && len(acc.Devices) == 0 {
		return nil
	}
	if acc.Model == "" && len(acc.Devices) > 0 {
		acc.Model = acc.Devices[0].Name
	}
	for _, d := range acc.Devices {
		if strings.TrimSpace(d.UUID) != "" {
			acc.UUIDs = append(acc.UUIDs, d.UUID)
		}
		if d.UnifiedMemory {
			acc.Unified = true
		}
	}
	// Unified-memory parts (APUs/SoCs) budget against the shared host pool;
	// VRAM+GTT is only the fallback when host memory cannot be read.
	acc.Devices = fillUnifiedMemory(acc.Devices)
	return acc
}

// ProbeAMD returns the AMD devices visible to the host. It is the AMD
// counterpart of Probe and is used by the flashserver inventory.
func ProbeAMD(ctx context.Context) ([]Device, error) {
	acc := DetectAMD(ctx)
	if acc == nil {
		return nil, fmt.Errorf("amd-smi: no AMD GPU detected")
	}
	if len(acc.Devices) == 0 {
		return nil, fmt.Errorf("amd-smi: no AMD device inventory")
	}
	return acc.Devices, nil
}

type amdSection struct {
	Index       int
	BDF         string
	MarketName  string
	GFX         string
	VRAMType    string
	VRAMSizeMB  int64
	Driver      string
	ComputeUnit int
}

type drmCard struct {
	Card      string
	BDF       string
	Name      string
	UUID      string
	VRAMTotal int64
	VRAMUsed  int64
	GTTTotal  int64
	GTTUsed   int64
}

var (
	reAMDGPU     = regexp.MustCompile(`^GPU:\s*([0-9]+)\s*$`)
	reROCMVer    = regexp.MustCompile(`(?i)ROCm version:\s*([0-9]+)\.([0-9]+)`)
	reGFXName    = regexp.MustCompile(`(?i)\bName:\s*(gfx[0-9a-z]+)`)
	reGFXLine    = regexp.MustCompile(`(?i)GFX Version:\s*(gfx[0-9a-z]+)`)
	reCardSeries = regexp.MustCompile(`(?im)Card Series:\s*([^\r\n]+)`)
	reCardName   = regexp.MustCompile(`^card([0-9]+)$`)
)

func runTool(ctx context.Context, name string, args ...string) (string, error) {
	c, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, name, args...).Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func probeAMDDevices(ctx context.Context, runtimeTag string) (gfx, model string, devices []Device) {
	cards := readDRMCards()
	if out, err := runTool(ctx, "amd-smi", "static"); err == nil {
		sections := parseAMDStatic(out)
		if len(sections) > 0 {
			gfx = sections[0].GFX
			model = sections[0].MarketName
			devices = devicesFromSections(sections, cards, runtimeTag)
			if len(devices) > 0 {
				return gfx, model, devices
			}
		}
	}
	if out, err := runTool(ctx, "rocm-smi", "--showproductname"); err == nil {
		gfx, model = parseROCmSMI(out)
		if gfx != "" || model != "" || len(cards) > 0 {
			return gfx, model, devicesFromCards(cards, gfx, model, runtimeTag)
		}
	}
	if out, err := runTool(ctx, "rocminfo"); err == nil {
		gfx, model = parseROCmInfo(out)
	}
	return gfx, model, devicesFromCards(cards, gfx, model, runtimeTag)
}

func devicesFromSections(sections []amdSection, cards []drmCard, runtimeTag string) []Device {
	byBDF := map[string]drmCard{}
	for _, c := range cards {
		if c.BDF != "" {
			byBDF[strings.ToLower(c.BDF)] = c
		}
	}
	out := make([]Device, 0, len(sections))
	for i, s := range sections {
		card, ok := byBDF[strings.ToLower(strings.TrimSpace(s.BDF))]
		if !ok && i < len(cards) {
			card = cards[i]
		}
		out = append(out, deviceFromCard(i, card, s, runtimeTag))
	}
	return out
}

func devicesFromCards(cards []drmCard, gfx, model, runtimeTag string) []Device {
	out := make([]Device, 0, len(cards))
	for i, c := range cards {
		sec := amdSection{Index: i, BDF: c.BDF, MarketName: model, GFX: gfx}
		out = append(out, deviceFromCard(i, c, sec, runtimeTag))
	}
	return out
}

func deviceFromCard(index int, card drmCard, s amdSection, runtimeTag string) Device {
	unified := isUnifiedMemory(s.VRAMType, card.VRAMTotal, card.GTTTotal)
	total, used := card.VRAMTotal, card.VRAMUsed
	if unified {
		// Fallback view only; DetectAMD replaces unified devices with the
		// shared host memory pool through fillUnifiedMemory.
		total += card.GTTTotal
		used += card.GTTUsed
	}
	if total == 0 && s.VRAMSizeMB > 0 {
		total = s.VRAMSizeMB * 1024 * 1024
	}
	if used > total {
		used = total
	}
	name := strings.TrimSpace(s.MarketName)
	if name == "" {
		name = strings.TrimSpace(card.Name)
	}
	gfx := strings.TrimSpace(s.GFX)
	if gfx == "" {
		gfx = strings.TrimSpace(card.Name)
	}
	return Device{
		Index:         index,
		Name:          name,
		Vendor:        "amd",
		Kind:          "rocm",
		Accel:         gfx,
		RuntimeTag:    runtimeTag,
		UnifiedMemory: unified,
		MemoryTotal:   total,
		MemoryUsed:    used,
		MemoryFree:    total - used,
		DriverVersion: strings.TrimSpace(s.Driver),
		UUID:          strings.TrimSpace(card.UUID),
	}
}

// isUnifiedMemory distinguishes an APU (DDR/LPDDR system memory) from a dGPU
// (GDDR/HBM). The fallback uses the GTT aperture only when the dedicated VRAM
// is small, which matches Strix Halo-class parts without misclassifying MI300
// or RX 7900.
func isUnifiedMemory(vramType string, vramTotal, gttTotal int64) bool {
	t := strings.ToUpper(strings.TrimSpace(vramType))
	switch {
	case strings.Contains(t, "LPDDR"), strings.Contains(t, "DDR4"), strings.Contains(t, "DDR5"):
		return !strings.Contains(t, "GDDR")
	case strings.Contains(t, "GDDR"), strings.Contains(t, "HBM"):
		return false
	}
	return vramTotal > 0 && gttTotal > vramTotal && vramTotal <= 8<<30
}

func parseAMDStatic(out string) []amdSection {
	var sections []amdSection
	var cur *amdSection
	section := ""
	for _, line := range strings.Split(out, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if m := reAMDGPU.FindStringSubmatch(t); m != nil {
			idx, _ := strconv.Atoi(m[1])
			sections = append(sections, amdSection{Index: idx})
			cur = &sections[len(sections)-1]
			section = ""
			continue
		}
		if cur == nil {
			continue
		}
		if strings.HasSuffix(t, ":") && !strings.Contains(t, " ") {
			section = strings.ToLower(strings.TrimSuffix(t, ":"))
			continue
		}
		key, val, ok := strings.Cut(t, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch section {
		case "asic":
			switch key {
			case "MARKET_NAME":
				cur.MarketName = val
			case "TARGET_GRAPHICS_VERSION":
				cur.GFX = val
			case "NUM_COMPUTE_UNITS":
				cur.ComputeUnit, _ = strconv.Atoi(val)
			}
		case "vram":
			switch key {
			case "TYPE":
				cur.VRAMType = val
			case "SIZE":
				cur.VRAMSizeMB = parseMiB(val)
			}
		case "bus":
			if key == "BDF" {
				cur.BDF = val
			}
		case "driver":
			if key == "VERSION" {
				cur.Driver = val
			}
		}
	}
	return sections
}

func parseMiB(raw string) int64 {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0
	}
	unit := ""
	if len(fields) > 1 {
		unit = strings.ToUpper(fields[1])
	}
	switch unit {
	case "GB", "GIB":
		return v * 1024
	case "KB", "KIB":
		return v / 1024
	default:
		return v
	}
}

func parseROCmVersion(out string) string {
	m := reROCMVer.FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	return m[1] + m[2]
}

func parseROCmSMI(out string) (gfx, model string) {
	gfx = firstMatch(reGFXLine, out)
	if gfx == "" {
		gfx = firstMatch(reGFXName, out)
	}
	if m := reCardSeries.FindStringSubmatch(out); m != nil {
		model = strings.TrimSpace(m[1])
	}
	return gfx, model
}

func parseROCmInfo(out string) (gfx, model string) {
	inGPU := false
	for _, line := range strings.Split(out, "\n") {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if key == "Name" && strings.HasPrefix(strings.ToLower(val), "gfx") {
			inGPU = true
			if gfx == "" {
				gfx = val
			}
		}
		if key == "Marketing Name" && inGPU && model == "" {
			model = val
		}
	}
	return gfx, model
}

func firstMatch(re *regexp.Regexp, out string) string {
	if m := re.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

func detectROCmTag(ctx context.Context) string {
	if out, err := runTool(ctx, "amd-smi", "version"); err == nil {
		if tag := parseROCmVersion(out); tag != "" {
			return tag
		}
	}
	return rocmTagFromFiles()
}

func rocmTagFromEnv() string {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("FLASHCLI_ROCM_TAG")))
	raw = strings.TrimPrefix(raw, "rocm")
	return raw
}

func rocmTagFromFiles() string {
	patterns := []string{
		"/opt/rocm/core-*/.info/version",
		"/opt/rocm/.info/version",
		"/opt/rocm/share/doc/rocm/version",
	}
	best := ""
	var bestMaj, bestMin int
	for _, pattern := range patterns {
		matches, _ := filepath.Glob(pattern)
		for _, path := range matches {
			blob, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			m := reROCMVer.FindStringSubmatch("ROCM version: " + strings.TrimSpace(string(blob)))
			if m == nil {
				continue
			}
			maj, _ := strconv.Atoi(m[1])
			min, _ := strconv.Atoi(m[2])
			if best == "" || maj > bestMaj || (maj == bestMaj && min > bestMin) {
				best, bestMaj, bestMin = m[1]+m[2], maj, min
			}
		}
	}
	return best
}

func detectAMDGFXFromTools(ctx context.Context) string {
	if out, err := runTool(ctx, "rocminfo"); err == nil {
		if gfx, _ := parseROCmInfo(out); gfx != "" {
			return gfx
		}
	}
	return amdGFXFromKFD()
}

func amdGFXFromKFD() string {
	files, _ := filepath.Glob("/sys/class/kfd/kfd/topology/nodes/*/properties")
	sort.Strings(files)
	for _, path := range files {
		blob, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(blob), "\n") {
			key, val, ok := strings.Cut(line, " ")
			if !ok || key != "gfx_target_version" {
				continue
			}
			v, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || v == 0 {
				continue
			}
			return decodeGFXTarget(v)
		}
	}
	return ""
}

// decodeGFXTarget converts the KFD gfx_target_version encoding (for example
// 110501) to the marketing gfx name (gfx1151).
func decodeGFXTarget(v int) string {
	major := v / 10000
	minor := (v / 100) % 100
	step := v % 100
	suffix := strconv.Itoa(step)
	if step == 10 {
		// KFD encodes the "a" stepping as 10 (for example gfx90a -> 90010).
		suffix = "a"
	}
	return fmt.Sprintf("gfx%d%d%s", major, minor, suffix)
}

func readDRMCards() []drmCard {
	matches, _ := filepath.Glob("/sys/class/drm/card[0-9]*")
	var cards []drmCard
	for _, dir := range matches {
		base := filepath.Base(dir)
		if !reCardName.MatchString(base) {
			continue
		}
		dev := filepath.Join(dir, "device")
		card := drmCard{
			Card:      base,
			BDF:       readBDF(filepath.Join(dev, "uevent")),
			UUID:      cleanAMDGPUUUID(readTrim(filepath.Join(dev, "unique_id"))),
			VRAMTotal: readInt(filepath.Join(dev, "mem_info_vram_total")),
			VRAMUsed:  readInt(filepath.Join(dev, "mem_info_vram_used")),
			GTTTotal:  readInt(filepath.Join(dev, "mem_info_gtt_total")),
			GTTUsed:   readInt(filepath.Join(dev, "mem_info_gtt_used")),
		}
		cards = append(cards, card)
	}
	sort.Slice(cards, func(i, j int) bool { return cards[i].Card < cards[j].Card })
	return cards
}

func readBDF(path string) string {
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(blob), "\n") {
		key, val, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(key) == "PCI_SLOT_NAME" {
			return strings.TrimSpace(val)
		}
	}
	return ""
}

func readTrim(path string) string {
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(blob))
}

func readInt(path string) int64 {
	raw := readTrim(path)
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func cleanAMDGPUUUID(raw string) string {
	s := strings.TrimSpace(strings.Trim(raw, "{}"))
	if s == "" || strings.EqualFold(s, "N/A") || strings.EqualFold(s, "unknown") {
		return ""
	}
	lower := strings.ToLower(s)
	if lower == "0x0" || lower == "0" {
		return ""
	}
	if strings.HasPrefix(strings.ToUpper(s), "GPU-") {
		// rocminfo masks the UUID as GPU-XX on some drivers.
		return ""
	}
	return s
}
