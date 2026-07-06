package collect

import (
	"bufio"
	"io"
	"os"
	"strings"
	"sync"
)

// pci.ids parser — resolves "vvvv:dddd" to human names. Device lines commonly look like
// "GA102 [GeForce RTX 3090 Ti]"; the bracketed marketing name becomes the display name.

var pciIDPaths = []string{"/usr/share/hwdata/pci.ids", "/usr/share/misc/pci.ids"}

type pciIDs struct {
	once    sync.Once
	vendors map[string]string            // vendor id → vendor name
	devices map[string]map[string]string // vendor id → device id → device name
}

func newPciIDs() *pciIDs { return &pciIDs{} }

func (p *pciIDs) load() {
	p.vendors = map[string]string{}
	p.devices = map[string]map[string]string{}
	for _, path := range pciIDPaths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		p.parse(f)
		f.Close()
		return
	}
}

func (p *pciIDs) parse(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	curVendor := ""
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "\t\t") {
			continue // subsystem lines
		}
		if strings.HasPrefix(line, "\t") {
			if curVendor == "" {
				continue
			}
			body := strings.TrimPrefix(line, "\t")
			id, name, ok := splitIDName(body)
			if !ok {
				continue
			}
			if p.devices[curVendor] == nil {
				p.devices[curVendor] = map[string]string{}
			}
			p.devices[curVendor][id] = name
			continue
		}
		// vendor line — stop at the class section ("C xx  name")
		if strings.HasPrefix(line, "C ") {
			break
		}
		id, name, ok := splitIDName(line)
		if !ok {
			continue
		}
		curVendor = id
		p.vendors[id] = name
	}
}

func splitIDName(s string) (string, string, bool) {
	i := strings.IndexAny(s, " \t")
	if i != 4 {
		return "", "", false
	}
	id := strings.ToLower(s[:4])
	name := strings.TrimSpace(s[i:])
	if name == "" {
		return "", "", false
	}
	return id, name, true
}

// lookup returns (displayName, fullName, ok) for a "vvvv:dddd" id.
func (p *pciIDs) lookup(pciID string) (string, string, bool) {
	p.once.Do(p.load)
	parts := strings.SplitN(strings.ToLower(pciID), ":", 2)
	if len(parts) != 2 {
		return "", "", false
	}
	devName, ok := p.devices[parts[0]][parts[1]]
	if !ok {
		return "", "", false
	}
	display := devName
	if i := strings.IndexByte(devName, '['); i >= 0 {
		if j := strings.IndexByte(devName[i:], ']'); j > 1 {
			display = devName[i+1 : i+j]
		}
	}
	full := devName
	if vn, ok := p.vendors[parts[0]]; ok {
		full = vn + " " + devName
	}
	return display, full, true
}
