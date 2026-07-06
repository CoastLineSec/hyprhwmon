package collect

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/godbus/dbus/v5"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// SMART drive health via udisks2's system D-Bus API — no root needed for property reads
// (udisksd refreshes SMART itself every ~10 minutes). Wear/attributes use
// SmartGetAttributes(), which may require polkit allow_active; on NotAuthorized we
// degrade to the property set. USB bridges usually expose no SMART → "unsupported".
// If udisksd is missing entirely, drives are listed from /sys/block as "unavailable".

const (
	udisksBus     = "org.freedesktop.UDisks2"
	udisksPath    = "/org/freedesktop/UDisks2"
	ifaceDrive    = "org.freedesktop.UDisks2.Drive"
	ifaceAta      = "org.freedesktop.UDisks2.Drive.Ata"
	ifaceNvme     = "org.freedesktop.UDisks2.NVMe.Controller"
	ifaceBlock    = "org.freedesktop.UDisks2.Block"
	ifacePartition = "org.freedesktop.UDisks2.Partition"
)

type managedObjects map[dbus.ObjectPath]map[string]map[string]dbus.Variant

func prop[T any](m map[string]dbus.Variant, key string) (T, bool) {
	var zero T
	v, ok := m[key]
	if !ok {
		return zero, false
	}
	t, ok := v.Value().(T)
	if !ok {
		return zero, false
	}
	return t, true
}

func kelvinToC(k float64) float64 {
	if k <= 0 {
		return 0
	}
	return k - 273.15
}

func SampleSmart(refresh bool) *state.SmartReport {
	conn, err := dbus.SystemBus()
	if err != nil {
		return smartUnavailable()
	}

	var objs managedObjects
	om := conn.Object(udisksBus, udisksPath)
	if err := om.Call("org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&objs); err != nil {
		return smartUnavailable()
	}

	// map drive object path → block device name (whole-disk block only)
	devByDrive := map[dbus.ObjectPath]string{}
	for _, ifaces := range objs {
		blk, ok := ifaces[ifaceBlock]
		if !ok {
			continue
		}
		if _, isPart := ifaces[ifacePartition]; isPart {
			continue
		}
		drv, _ := prop[dbus.ObjectPath](blk, "Drive")
		if drv == "" || drv == "/" {
			continue
		}
		if raw, ok := prop[[]byte](blk, "PreferredDevice"); ok {
			devByDrive[drv] = strings.TrimRight(string(raw), "\x00")
		}
	}

	rep := &state.SmartReport{}
	for path, ifaces := range objs {
		dp, ok := ifaces[ifaceDrive]
		if !ok {
			continue
		}
		model, _ := prop[string](dp, "Model")
		size, _ := prop[uint64](dp, "Size")
		bus, _ := prop[string](dp, "ConnectionBus")
		removable, _ := prop[bool](dp, "Removable")
		rot := false
		if rr, ok := prop[int32](dp, "RotationRate"); ok && rr != 0 {
			rot = true
		}
		id, _ := prop[string](dp, "Id")

		d := state.SmartDrive{
			ID:         id,
			Device:     devByDrive[path],
			Model:      model,
			SizeBytes:  size,
			Bus:        bus,
			Rotational: rot,
			Removable:  removable,
			Source:     "unsupported",
		}

		if nv, ok := ifaces[ifaceNvme]; ok {
			d.Source = "udisks-basic"
			if refresh {
				_ = conn.Object(udisksBus, path).Call(ifaceNvme+".SmartUpdate", 0, map[string]dbus.Variant{}).Err
			}
			if t, ok := prop[uint16](nv, "SmartTemperature"); ok {
				d.TempC = kelvinToC(float64(t))
			}
			if h, ok := prop[uint64](nv, "SmartPowerOnHours"); ok {
				d.PowerOnHours = h
			}
			if w, ok := prop[[]string](nv, "SmartCriticalWarning"); ok {
				d.CriticalWarnings = w
				healthy := len(w) == 0
				d.Healthy = &healthy
			}
			if s, ok := prop[string](nv, "SmartSelftestStatus"); ok {
				d.SelftestStatus = s
			}
			if u, ok := prop[uint64](nv, "SmartUpdated"); ok {
				d.UpdatedUnix = int64(u)
			}
			// attributes (may need polkit allow_active; degrade quietly)
			var attrs map[string]dbus.Variant
			call := conn.Object(udisksBus, path).Call(ifaceNvme+".SmartGetAttributes", 0, map[string]dbus.Variant{})
			if call.Err == nil && call.Store(&attrs) == nil {
				if v, ok := attrs["percent_used"]; ok {
					switch n := v.Value().(type) {
					case uint8:
						f := float64(n)
						d.WearPercent = &f
					case int32:
						f := float64(n)
						d.WearPercent = &f
					case uint64:
						f := float64(n)
						d.WearPercent = &f
					}
				}
				d.Source = "udisks"
			}
		} else if ata, ok := ifaces[ifaceAta]; ok {
			d.Source = "udisks-basic"
			if refresh {
				_ = conn.Object(udisksBus, path).Call(ifaceAta+".SmartUpdate", 0, map[string]dbus.Variant{}).Err
			}
			if f, ok := prop[bool](ata, "SmartFailing"); ok {
				healthy := !f
				d.Healthy = &healthy
			}
			if t, ok := prop[float64](ata, "SmartTemperature"); ok {
				d.TempC = kelvinToC(t)
			}
			if s, ok := prop[uint64](ata, "SmartPowerOnSeconds"); ok {
				d.PowerOnHours = s / 3600
			}
			if b, ok := prop[int64](ata, "SmartNumBadSectors"); ok {
				d.BadSectors = &b
			}
			if u, ok := prop[uint64](ata, "SmartUpdated"); ok {
				d.UpdatedUnix = int64(u)
			}
			d.SelftestStatus, _ = prop[string](ata, "SmartSelftestStatus")
			// full attribute table (id 5 = reallocated sectors) — optional enrichment
			type ataAttr struct {
				ID      uint8
				Name    string
				Flags   uint16
				Value   int32
				Worst   int32
				Thresh  int32
				Pretty  int64
				PrettyU int32
				Expansion map[string]dbus.Variant
			}
			var attrs [][]interface{}
			call := conn.Object(udisksBus, path).Call(ifaceAta+".SmartGetAttributes", 0, map[string]dbus.Variant{})
			if call.Err == nil && call.Store(&attrs) == nil {
				for _, a := range attrs {
					if len(a) < 7 {
						continue
					}
					if id, ok := a[0].(uint8); ok && id == 5 {
						if pretty, ok := a[6].(int64); ok && d.BadSectors == nil {
							d.BadSectors = &pretty
						}
					}
				}
				d.Source = "udisks"
			}
		}

		rep.Drives = append(rep.Drives, d)
	}

	sort.Slice(rep.Drives, func(a, b int) bool { return rep.Drives[a].Device < rep.Drives[b].Device })
	return rep
}

// smartUnavailable lists block devices without health when udisksd is absent.
func smartUnavailable() *state.SmartReport {
	rep := &state.SmartReport{}
	blocks, _ := os.ReadDir("/sys/block")
	for _, b := range blocks {
		name := b.Name()
		if !wholeDiskRe.MatchString(name) {
			continue
		}
		d := state.SmartDrive{Device: "/dev/" + name, Source: "unavailable"}
		if m, ok := readTrimmed(filepath.Join("/sys/block", name, "device", "model")); ok {
			d.Model = m
		}
		if sz, ok := readInt(filepath.Join("/sys/block", name, "size")); ok {
			d.SizeBytes = uint64(sz) * 512
		}
		if r, ok := readInt(filepath.Join("/sys/block", name, "queue", "rotational")); ok {
			d.Rotational = r == 1
		}
		rep.Drives = append(rep.Drives, d)
	}
	return rep
}
