package collect

import "fmt"

// HumanBytes renders 1024-base sizes the way shells already display them:
// below 1024 → "512B"; above → one decimal + K/M/G/T/P/E suffix ("1.8T").
func HumanBytes(b uint64) string {
	if b < 1024 {
		return fmt.Sprintf("%dB", b)
	}
	units := "KMGTPE"
	v := float64(b)
	i := -1
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	return fmt.Sprintf("%.1f%c", v, units[i])
}

// Percent renders "43%" (no decimals).
func Percent(p float64) string {
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	return fmt.Sprintf("%.0f%%", p)
}
