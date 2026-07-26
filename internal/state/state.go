// Package state defines hyprhwmon's wire schema. Field names and formats are a stable
// contract consumed by shells (see PROTOCOL.md); change them only with a protocol bump.
package state

// Module tokens accepted in setModules / one-shot commands.
const (
	ModCPU        = "cpu"
	ModMemory     = "memory"
	ModNetwork    = "network"
	ModDisk       = "disk"
	ModDiskMounts = "diskmounts"
	ModProcesses  = "processes"
	ModSystem     = "system"
	ModGPU        = "gpu"
	ModPower      = "power"
)

var AllModules = []string{ModCPU, ModMemory, ModNetwork, ModDisk, ModDiskMounts, ModProcesses, ModSystem, ModGPU, ModPower}

// State is one sampled snapshot. Modules absent from the active set are nil/omitted.
type State struct {
	Seq        int64    `json:"seq"`
	TsMs       int64    `json:"tsMs"`
	IntervalMs int      `json:"intervalMs"`
	Modules    []string `json:"modules"`

	CPU        *CPUInfo      `json:"cpu,omitempty"`
	Memory     *MemoryInfo   `json:"memory,omitempty"`
	Network    *NetworkInfo  `json:"network,omitempty"`
	Disk       *DiskIOInfo   `json:"disk,omitempty"`
	DiskMounts []MountInfo   `json:"diskmounts,omitempty"`
	Processes  []ProcInfo    `json:"processes,omitempty"`
	System     *SystemInfo   `json:"system,omitempty"`
	Power      *PowerInfo    `json:"power,omitempty"`
	Hardware   *HardwareInfo `json:"hardware,omitempty"`
	GPUs       []GPUInfo     `json:"gpus,omitempty"`
}

type CPUInfo struct {
	Count       int       `json:"count"`
	Model       string    `json:"model"`
	Frequency   float64   `json:"frequency"` // MHz (max of scaling_cur_freq)
	Temperature float64   `json:"temperature"`
	Usage       float64   `json:"usage"` // 0-100; 0 on warm-up sample
	CoreUsage   []float64 `json:"coreUsage"`
}

// MemoryInfo values are in KB (matching /proc/meminfo). Used = Total - Available.
type MemoryInfo struct {
	Total       uint64  `json:"total"`
	Used        uint64  `json:"used"`
	Free        uint64  `json:"free"`
	Available   uint64  `json:"available"`
	Buffers     uint64  `json:"buffers"`
	Cached      uint64  `json:"cached"`
	Shared      uint64  `json:"shared"`
	SwapTotal   uint64  `json:"swaptotal"`
	SwapFree    uint64  `json:"swapfree"`
	UsedPercent float64 `json:"usedPercent"`
}

type NetIface struct {
	Name   string  `json:"name"`
	Rx     uint64  `json:"rx"` // cumulative bytes
	Tx     uint64  `json:"tx"`
	RxRate float64 `json:"rxRate"` // bytes/sec
	TxRate float64 `json:"txRate"`
}

type NetworkInfo struct {
	Interfaces  []NetIface `json:"interfaces"`
	TotalRxRate float64    `json:"totalRxRate"`
	TotalTxRate float64    `json:"totalTxRate"`
}

type DiskDev struct {
	Name       string  `json:"name"`
	ReadBytes  uint64  `json:"readBytes"`
	WriteBytes uint64  `json:"writeBytes"`
	ReadRate   float64 `json:"readRate"` // bytes/sec
	WriteRate  float64 `json:"writeRate"`
}

type DiskIOInfo struct {
	Devices        []DiskDev `json:"devices"`
	TotalReadRate  float64   `json:"totalReadRate"`
	TotalWriteRate float64   `json:"totalWriteRate"`
}

// MountInfo deliberately carries BOTH the df-style human strings and numeric bytes:
// existing shell consumers read the strings; numeric consumers use the *Bytes/total keys.
type MountInfo struct {
	Device     string `json:"device"`
	Mount      string `json:"mount"`
	Mountpoint string `json:"mountpoint"` // == Mount
	FSType     string `json:"fstype"`
	Size       string `json:"size"` // humanized, 1024-base, e.g. "1.8T"
	Used       string `json:"used"`
	Avail      string `json:"avail"`
	Percent    string `json:"percent"` // "43%"
	SizeBytes  uint64 `json:"sizeBytes"`
	UsedBytes  uint64 `json:"usedBytes"`
	AvailBytes uint64 `json:"availBytes"`
	Total      uint64 `json:"total"` // == SizeBytes
}

type ProcInfo struct {
	PID           int32   `json:"pid"`
	PPID          int32   `json:"ppid"`
	CPU           float64 `json:"cpu"` // % of total capacity; 0 on warm-up
	MemoryPercent float64 `json:"memoryPercent"`
	MemoryKB      uint64  `json:"memoryKB"` // PSS when read, else RSS
	PSSKB         uint64  `json:"pssKB"`
	PSSPercent    float64 `json:"pssPercent"`
	RSSKB         uint64  `json:"rssKB"`
	RSSPercent    float64 `json:"rssPercent"`
	Command       string  `json:"command"`
	FullCommand   string  `json:"fullCommand"`
	Username      string  `json:"username"`
	State         string  `json:"state,omitempty"`        // R/S/D/Z/T/… from /proc/[pid]/stat
	Threads       int32   `json:"threads,omitempty"`      // num_threads
	StartedUnix   int64   `json:"startedUnix,omitempty"`  // boot time + starttime/CLK_TCK
	StartedTicks  uint64  `json:"startedTicks,omitempty"` // exact /proc starttime identity
}

type SystemInfo struct {
	LoadAvg   string `json:"loadavg"` // "0.52 0.48 0.46"
	Processes int    `json:"processes"`
	Threads   int    `json:"threads"`
	BootTime  string `json:"boottime"` // "2006-01-02 15:04:05" local time
	UptimeSec int64  `json:"uptimeSec"`
}

type BIOSInfo struct {
	Vendor      string `json:"vendor"`
	Version     string `json:"version"`
	Date        string `json:"date"`
	Motherboard string `json:"motherboard"`
}

type HardwareInfo struct {
	Hostname string   `json:"hostname"`
	Kernel   string   `json:"kernel"`
	Distro   string   `json:"distro"`
	Arch     string   `json:"arch"`
	BIOS     BIOSInfo `json:"bios"`
}

type GPUInfo struct {
	Index       int     `json:"index"`
	Card        string  `json:"card"`   // "card0"
	PciBus      string  `json:"pciBus"` // "0000:03:00.0"
	PciID       string  `json:"pciId"`  // "10de:2203"
	Vendor      string  `json:"vendor"`
	Driver      string  `json:"driver"`
	DisplayName string  `json:"displayName"`
	FullName    string  `json:"fullName"`
	Temperature float64 `json:"temperature"` // 0 when not watched

	HotspotTemp  *float64 `json:"hotspotTemp,omitempty"`
	MemTemp      *float64 `json:"memTemp,omitempty"`
	BusyPercent  *float64 `json:"busyPercent,omitempty"`
	VRAMUsedMB   *float64 `json:"vramUsedMB,omitempty"`
	VRAMTotalMB  *float64 `json:"vramTotalMB,omitempty"`
	PowerWatts   *float64 `json:"powerWatts,omitempty"`
	FanRPM       *float64 `json:"fanRPM,omitempty"`
	CoreClockMHz *float64 `json:"coreClockMHz,omitempty"`
	MemClockMHz  *float64 `json:"memClockMHz,omitempty"`
	VoltageMV    *float64 `json:"voltageMV,omitempty"`
}

// PowerInfo — RAPL package/domain power plus a component total (CPU package + discrete
// GPU draw). Explicitly NOT wall power: only what the hardware exposes counters for.
type PowerDomain struct {
	Name     string  `json:"name"`
	Watts    float64 `json:"watts"`
	TopLevel bool    `json:"topLevel"`
}

type PowerInfo struct {
	Available           bool          `json:"available"`
	Hint                string        `json:"hint,omitempty"`
	Domains             []PowerDomain `json:"domains,omitempty"`
	CPUPackageWatts     float64       `json:"cpuPackageWatts"`
	ComponentTotalWatts float64       `json:"componentTotalWatts"`
}

// SensorsReport is the on-demand full hwmon enumeration.
type SensorChannel struct {
	Label string  `json:"label"`
	Value float64 `json:"value"`
	Max   float64 `json:"max,omitempty"`
	Crit  float64 `json:"crit,omitempty"`
}

type SensorChip struct {
	Hwmon    string          `json:"hwmon"` // "hwmon4"
	Name     string          `json:"name"`  // "xe"
	Temps    []SensorChannel `json:"temps,omitempty"`
	Fans     []SensorChannel `json:"fans,omitempty"`
	Power    []SensorChannel `json:"power,omitempty"`    // watts
	Voltages []SensorChannel `json:"voltages,omitempty"` // mV
	Energy   []SensorChannel `json:"energy,omitempty"`   // µJ counters
}

type SensorsReport struct {
	Chips []SensorChip `json:"chips"`
}

// SmartReport is the on-demand drive-health report (udisks2-backed).
type SmartDrive struct {
	ID               string   `json:"id"`
	Device           string   `json:"device"`
	Model            string   `json:"model"`
	SizeBytes        uint64   `json:"sizeBytes"`
	Bus              string   `json:"bus"`
	Rotational       bool     `json:"rotational"`
	Removable        bool     `json:"removable"`
	Healthy          *bool    `json:"healthy"` // null = unknown/unsupported
	TempC            float64  `json:"tempC,omitempty"`
	PowerOnHours     uint64   `json:"powerOnHours,omitempty"`
	WearPercent      *float64 `json:"wearPercent,omitempty"`
	BadSectors       *int64   `json:"badSectors,omitempty"`
	CriticalWarnings []string `json:"criticalWarnings,omitempty"`
	SelftestStatus   string   `json:"selftestStatus,omitempty"`
	UpdatedUnix      int64    `json:"updatedUnix,omitempty"`
	RefreshError     string   `json:"refreshError,omitempty"`
	Source           string   `json:"source"` // udisks | udisks-basic | unsupported | unavailable
}

type SmartReport struct {
	Drives []SmartDrive `json:"drives"`
}
