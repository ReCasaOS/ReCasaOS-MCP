package mcpserver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Summary is the answer of GET /v2/mcp/summary, contract schema 1.
// Units: bytes, bytes/s, seconds, percent, degrees Celsius.
type Summary struct {
	Schema         int      `json:"schema"`
	Version        *string  `json:"version"`
	Update         *Update  `json:"update"`
	UptimeSeconds  *int64   `json:"uptime_seconds"`
	RebootRequired bool     `json:"reboot_required"`
	Load           *Load    `json:"load"`
	CPU            *CPU     `json:"cpu"`
	Memory         *Memory  `json:"memory"`
	Network        *Network `json:"network"`
	GPU            []GPU    `json:"gpu"`
	Volumes        []Volume `json:"volumes"`
	Disks          []Disk   `json:"disks"`
	Errors         []string `json:"errors"`
}

// MarshalJSON writes the four lists as [] when they are nil, as the contract promises.
func (s Summary) MarshalJSON() ([]byte, error) {
	type plain Summary
	if s.GPU == nil {
		s.GPU = []GPU{}
	}
	if s.Volumes == nil {
		s.Volumes = []Volume{}
	}
	if s.Disks == nil {
		s.Disks = []Disk{}
	}
	if s.Errors == nil {
		s.Errors = []string{}
	}
	return json.Marshal(plain(s))
}

// Update tells whether a newer release exists and which.
type Update struct {
	Available bool    `json:"available"`
	Latest    *string `json:"latest"`
}

// Load is the load average over 1, 5 and 15 minutes.
type Load struct {
	One     float64 `json:"1"`
	Five    float64 `json:"5"`
	Fifteen float64 `json:"15"`
}

// CPU is the processor reading; Cores is null when the box gives no per-core figure.
type CPU struct {
	Model       *string   `json:"model"`
	Percent     float64   `json:"percent"`
	Cores       []float64 `json:"cores"`
	Temperature *float64  `json:"temperature"`
}

// Memory is the RAM in bytes.
type Memory struct {
	Total     uint64 `json:"total"`
	Used      uint64 `json:"used"`
	Available uint64 `json:"available"`
}

// Network is the throughput in bytes per second.
type Network struct {
	Up   uint64 `json:"up"`
	Down uint64 `json:"down"`
}

// GPU is one graphics card; a figure the box cannot read is null.
type GPU struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Vendor      string   `json:"vendor"`
	Load        *float64 `json:"load"`
	MemoryUsed  *float64 `json:"memory_used"`
	MemoryTotal *float64 `json:"memory_total"`
	Temperature *float64 `json:"temperature"`
}

// Volume is one mounted filesystem, sizes in bytes.
type Volume struct {
	Name       string `json:"name"`
	MountPoint string `json:"mount_point"`
	Disk       string `json:"disk"`
	Size       uint64 `json:"size"`
	Used       uint64 `json:"used"`
	Available  uint64 `json:"available"`
}

// Disk is one physical drive with its SMART verdict.
type Disk struct {
	Name        string   `json:"name"`
	Model       *string  `json:"model"`
	Temperature *float64 `json:"temperature"`
	Smart       string   `json:"smart"`
	Healthy     bool     `json:"healthy"`
}

// utilization is what /v1/sys/utilization gives, reduced to the contract.
type utilization struct {
	CPU      *CPU
	Memory   *Memory
	GPU      []GPU
	Sent     uint64
	Received uint64
}

// celsius turns the core's integer reading into a pointer; 0 means no sensor.
func celsius(v float64) *float64 {
	if v == 0 {
		return nil
	}
	return &v
}

// parseUtilization reads the body of /v1/sys/utilization.
func parseUtilization(body []byte) (utilization, error) {
	var in struct {
		Data struct {
			CPU struct {
				Percent     float64   `json:"percent"`
				PerCore     []float64 `json:"per_core"`
				Temperature float64   `json:"temperature"`
			} `json:"cpu"`
			Mem struct {
				Total     uint64 `json:"total"`
				Available uint64 `json:"available"`
				Used      uint64 `json:"used"`
			} `json:"mem"`
			Net []struct {
				Sent uint64 `json:"bytesSent"`
				Recv uint64 `json:"bytesRecv"`
			} `json:"net"`
			GPU []struct {
				Index       int      `json:"index"`
				Address     string   `json:"address"`
				Vendor      string   `json:"vendor"`
				Name        string   `json:"name"`
				Load        *float64 `json:"load"`
				MemoryUsed  *float64 `json:"memory_used"`
				MemoryTotal *float64 `json:"memory_total"`
				Temperature *float64 `json:"temperature"`
			} `json:"gpu"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return utilization{}, err
	}
	d := in.Data
	u := utilization{
		CPU:    &CPU{Percent: d.CPU.Percent, Cores: d.CPU.PerCore, Temperature: celsius(d.CPU.Temperature)},
		Memory: &Memory{Total: d.Mem.Total, Used: d.Mem.Used, Available: d.Mem.Available},
		GPU:    []GPU{},
	}
	for _, n := range d.Net {
		u.Sent += n.Sent
		u.Received += n.Recv
	}
	for _, g := range d.GPU {
		id := g.Address
		if id == "" {
			id = strconv.Itoa(g.Index)
		}
		u.GPU = append(u.GPU, GPU{ID: id, Name: g.Name, Vendor: g.Vendor, Load: g.Load,
			MemoryUsed: g.MemoryUsed, MemoryTotal: g.MemoryTotal, Temperature: g.Temperature})
	}
	return u, nil
}

// parseDisks reads the body of /v1/disks.
func parseDisks(body []byte) ([]Disk, error) {
	var in struct {
		Data struct {
			Disks []struct {
				Name        string  `json:"name"`
				Model       string  `json:"model"`
				Temperature float64 `json:"temperature"`
				Smart       string  `json:"smart_status"`
				Health      string  `json:"health"`
			} `json:"disks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, err
	}
	disks := []Disk{}
	for _, d := range in.Data.Disks {
		var model *string
		if d.Model != "" {
			model = &d.Model
		}
		disks = append(disks, Disk{Name: d.Name, Model: model, Temperature: celsius(d.Temperature),
			Smart: d.Smart, Healthy: d.Health == "true"})
	}
	return disks, nil
}

// parseStorage reads the body of /v1/storage?system=1.
func parseStorage(body []byte) ([]Volume, error) {
	var in struct {
		Data []struct {
			Path     string `json:"path"`
			Children []struct {
				Label      string `json:"label"`
				MountPoint string `json:"mount_point"`
				Size       string `json:"size"`
				Used       string `json:"used"`
				Avail      string `json:"avail"`
			} `json:"children"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, err
	}
	vols := []Volume{}
	for _, s := range in.Data {
		disk := ""
		if s.Path != "" {
			disk = filepath.Base(s.Path)
		}
		for _, c := range s.Children {
			size, e1 := strconv.ParseUint(c.Size, 10, 64)
			used, e2 := strconv.ParseUint(c.Used, 10, 64)
			avail, e3 := strconv.ParseUint(c.Avail, 10, 64)
			if e1 != nil || e2 != nil || e3 != nil || c.MountPoint == "" {
				continue
			}
			name := c.Label
			if name == "" {
				name = c.MountPoint
			}
			vols = append(vols, Volume{Name: name, MountPoint: c.MountPoint, Disk: disk, Size: size, Used: used, Available: avail})
		}
	}
	return vols, nil
}

// parseVersion reads the body of /v1/sys/version/check.
func parseVersion(body []byte) (version *string, update *Update, err error) {
	var in struct {
		Data struct {
			Current    string `json:"current_version"`
			NeedUpdate bool   `json:"need_update"`
			Version    struct {
				Version string `json:"version"`
			} `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, nil, err
	}
	update = &Update{Available: in.Data.NeedUpdate}
	// the core strips the "v" from the current version but not from the release tag
	if v := strings.TrimPrefix(in.Data.Version.Version, "v"); v != "" {
		update.Latest = &v
	}
	current := strings.TrimPrefix(in.Data.Current, "v")
	return &current, update, nil
}

// local is what the module reads from its own host files.
type local struct {
	Model  *string
	Uptime *int64
	Load   *Load
	Reboot bool
}

// readLocal reads /proc and the reboot flag under root; a file it cannot read leaves its field empty.
func readLocal(root string) local {
	var l local
	if f, err := os.Open(filepath.Join(root, "proc/cpuinfo")); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if k, v, ok := strings.Cut(sc.Text(), ":"); ok && strings.TrimSpace(k) == "model name" {
				m := strings.TrimSpace(v)
				l.Model = &m
				break
			}
		}
		f.Close()
	}
	if b, err := os.ReadFile(filepath.Join(root, "proc/uptime")); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if s, err := strconv.ParseFloat(f[0], 64); err == nil {
				u := int64(s)
				l.Uptime = &u
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(root, "proc/loadavg")); err == nil {
		if f := strings.Fields(string(bytes.TrimSpace(b))); len(f) >= 3 {
			a, e1 := strconv.ParseFloat(f[0], 64)
			b, e2 := strconv.ParseFloat(f[1], 64)
			c, e3 := strconv.ParseFloat(f[2], 64)
			if e1 == nil && e2 == nil && e3 == nil {
				l.Load = &Load{a, b, c}
			}
		}
	}
	_, err := os.Stat(filepath.Join(root, "var/run/reboot-required"))
	l.Reboot = err == nil
	return l
}

// maxRateGap is the longest span between two readings that still gives a rate: a reading up to
// two minutes after the last one still gives one (Homarr's slowest preset refreshes every 60 s).
const maxRateGap = 2 * time.Minute

// rate turns the core's growing byte counters into bytes per second between two calls.
// It is safe for concurrent use.
type rate struct {
	mu       sync.Mutex
	sent     uint64
	received uint64
	at       time.Time
}

// next records the counters and returns the rate since the previous call, or nil when there is
// none to give: first reading, a counter that went back, or a reading more than two minutes after the last.
// A reading older than the stored one (calls finishing out of order) gives nil and is dropped.
func (r *rate) next(sent, received uint64, at time.Time) *Network {
	r.mu.Lock()
	defer r.mu.Unlock()
	if at.Before(r.at) {
		return nil
	}
	prevSent, prevRecv, prevAt := r.sent, r.received, r.at
	r.sent, r.received, r.at = sent, received, at
	secs := at.Sub(prevAt).Seconds()
	if prevAt.IsZero() || secs <= 0 || at.Sub(prevAt) > maxRateGap || sent < prevSent || received < prevRecv {
		return nil
	}
	return &Network{
		Up:   uint64(math.Round(float64(sent-prevSent) / secs)),
		Down: uint64(math.Round(float64(received-prevRecv) / secs)),
	}
}
